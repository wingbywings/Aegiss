// Command aegiss-recovery backs up, restores, and verifies persistent state.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"filippo.io/age"

	"github.com/wingbywings/Aegiss/config"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/recovery"
	"github.com/wingbywings/Aegiss/selfupdate"
)

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) < 2 {
		return errors.New("usage: aegiss-recovery <inventory|keygen|backup|restore|prune|retention-lock|activate|stage-update> [options]")
	}
	command := os.Args[1]
	flags := flag.NewFlagSet("aegiss-recovery "+command, flag.ContinueOnError)
	data := flags.String("data", os.Getenv("AEGISS_DATA_DIR"), "existing Aegiss data directory")
	project := flags.Int64("project", 0, "project ID, or 0 for the entire instance")
	var output, recipient, source, identity, exact, reason *string
	var expiry *time.Duration
	var unlock *bool
	switch command {
	case "inventory":
	case "keygen":
		output = flags.String("output", "", "new path for the private age identity")
	case "backup":
		output = flags.String("output", "", "new path for the encrypted backup")
		recipient = flags.String("recipient", os.Getenv("AEGISS_BACKUP_RECIPIENT"), "public age recipient")
	case "restore":
		source = flags.String("input", "", "encrypted backup file")
		identity = flags.String("identity", os.Getenv("AEGISS_BACKUP_IDENTITY_FILE"), "private age identity file")
	case "prune":
		expiry = flags.Duration("older-than", 7*24*time.Hour, "minimum age since last attempt lease")
		exact = flags.String("apply", "", "exact digest of the reviewed retention plan")
	case "retention-lock":
		reason = flags.String("reason", "", "project retention lock reason")
		unlock = flags.Bool("remove", false, "release the project's retention lock")
	case "activate":
		exact = flags.String("backup-id", "", "backup ID of the reviewed restored instance")
	case "stage-update":
		output = flags.String("current", "", "installed Aegiss binary")
		source = flags.String("candidate", "", "prepared Aegiss release binary")
		exact = flags.String("sha256", "", "binary digest from the reviewed release")
	default:
		return fmt.Errorf("unknown recovery command %q", command)
	}
	if err := flags.Parse(os.Args[2:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 {
		return errors.New("unexpected arguments")
	}
	if command == "keygen" {
		return generateIdentity(*output)
	}
	if command != "retention-lock" && *data == "" {
		return errors.New("specify an Aegiss data directory with -data or AEGISS_DATA_DIR")
	}
	dsn, _, err := config.PostgresDSN()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	encode := json.NewEncoder(os.Stdout)
	switch command {
	case "inventory":
		inventory, err := verifyInventory(ctx, dsn, *data, *project)
		if err != nil {
			return err
		}
		return encode.Encode(inventory)
	case "backup":
		key, err := age.ParseX25519Recipient(*recipient)
		if err != nil || *output == "" {
			return errors.New("specify a valid X25519 age recipient and a new output path")
		}
		manifest, err := recovery.Write(ctx, dsn, *data, *output, *project, key, rand.Text())
		if err != nil {
			return err
		}
		return encode.Encode(manifest)
	case "restore":
		if *source == "" || *project != 0 {
			return errors.New("specify the encrypted archive with -input; archive scope determines the restored project")
		}
		keys, err := recovery.ReadIdentity(*identity)
		if err != nil {
			return err
		}
		manifest, err := recovery.Restore(ctx, dsn, *source, *data, keys)
		if err != nil {
			return err
		}
		return encode.Encode(manifest)
	case "prune":
		plan, err := recovery.Prune(ctx, dsn, *data, *project, *expiry, *exact)
		if err != nil {
			return err
		}
		return encode.Encode(plan)
	case "retention-lock":
		release, err := db.LockMaintenance(ctx, dsn, true)
		if err != nil {
			return err
		}
		defer release()
		return db.SetRetentionLock(ctx, dsn, *project, *reason, *unlock)
	case "activate":
		if *exact == "" || *project != 0 {
			return errors.New("activation requires the restored instance's backup ID")
		}
		release, err := db.LockMaintenance(ctx, dsn, true)
		if err != nil {
			return err
		}
		defer release()
		if _, err := verifyInventory(ctx, dsn, *data, 0); err != nil {
			return err
		}
		return db.ActivateRecovery(ctx, dsn, *exact)
	case "stage-update":
		if *source == "" || *output == "" || *project != 0 {
			return errors.New("specify the current binary, candidate and reviewed checksum")
		}
		release, err := db.LockMaintenance(ctx, dsn, true)
		if err != nil {
			return err
		}
		defer release()
		if err := db.CheckUpgradeSchema(ctx, dsn); err != nil {
			return err
		}
		if _, err := verifyInventory(ctx, dsn, *data, 0); err != nil {
			return err
		}
		return selfupdate.StageLocal(ctx, *output, *source, *exact, db.EmbeddedSchemaVersion())
	}
	return errors.New("unrecognized recovery command")
}

func verifyInventory(ctx context.Context, dsn, data string, project int64) (db.BackupInventory, error) {
	inventory, err := db.InspectBackupInventory(ctx, dsn, project)
	if err != nil {
		return inventory, err
	}
	return inventory, execution.VerifyBackupInventory(ctx, data, inventory)
}

func generateIdentity(output string) error {
	if output == "" {
		return errors.New("specify a new private key path with -output")
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return err
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(file, identity.String())
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		_ = os.Remove(output)
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, identity.Recipient().String())
	return err
}
