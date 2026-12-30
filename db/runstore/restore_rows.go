package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// RestoreRecovery builds the schema and imports data in a single transaction.
// publish verifies and publishes the staged workspace before the database commit.
func RestoreRecovery(ctx context.Context, dsn string, catalog RecoveryCatalog, backupID string,
	load func(func(string, []json.RawMessage) error) error, publish func(BackupInventory) error) error {
	if err := validateRecoveryCatalog(catalog); err != nil {
		return err
	}
	pool, err := aegissPool(dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := initializeRecoverySchema(ctx, tx, catalog.Migrations); err != nil {
		return err
	}
	// Full archives replace instance settings seeded by migrations.
	if catalog.ProjectID == 0 {
		if slices.Contains(catalog.Tables, "global_role_models") {
			if _, err := tx.ExecContext(ctx, `DELETE FROM public.global_role_models`); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM public.task_preferences`); err != nil {
			return err
		}
	}
	constraints, err := prepareRecoveryConstraints(ctx, tx)
	if err != nil {
		return err
	}
	columns, err := recoveryColumns(ctx, tx)
	if err != nil {
		return err
	}
	if err := load(func(table string, rows []json.RawMessage) error {
		if !slices.Contains(catalog.Tables, table) || len(rows) == 0 {
			return errors.New("invalid backup table batch")
		}
		data, err := json.Marshal(rows)
		if err != nil {
			return err
		}
		name := recoveryTableName(table)
		fields := make([]string, 0, len(columns[table]))
		for _, column := range columns[table] {
			value := "t." + pgx.Identifier{column.Name}.Sanitize()
			if column.JSON {
				value = "(row.body->" + quoteRecoveryColumn(column.Name) + ")"
			}
			fields = append(fields, value)
		}
		query := `INSERT INTO ` + name + ` OVERRIDING SYSTEM VALUE SELECT ` + strings.Join(fields, ",") + `
		 FROM jsonb_array_elements($1::jsonb) row(body) CROSS JOIN LATERAL jsonb_populate_record(NULL::` + name + `,row.body) t`
		if _, err := tx.ExecContext(ctx, query, data); err != nil {
			return fmt.Errorf("restore %s: %w", table, err)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := restoreRecoverySequences(ctx, tx, catalog); err != nil {
		return err
	}
	if err := quarantineRestoredWork(ctx, tx, catalog, backupID); err != nil {
		return err
	}
	if err := finishRecoveryConstraints(ctx, tx, constraints); err != nil {
		return err
	}
	if catalog.ProjectID != 0 {
		var projects int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM public.projects`).Scan(&projects); err != nil {
			return err
		}
		if projects != 1 {
			return errors.New("project archive contains other project rows")
		}
	}
	inventory, err := backupInventoryTx(ctx, tx, catalog.ProjectID)
	if err != nil {
		return err
	}
	if !slices.Equal(inventory.Files, catalog.Files) {
		return errors.New("restored database references differ from the backup manifest")
	}
	if err := publish(inventory); err != nil {
		return err
	}
	return tx.Commit()
}

func initializeRecoverySchema(ctx context.Context, tx *sql.Tx, versions []RecoveryMigration) error {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(schemaLockKey)); err != nil {
		return err
	}
	var existing bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_class c
	 JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname NOT LIKE 'pg\_%' AND n.nspname<>'information_schema')`).Scan(&existing); err != nil {
		return err
	}
	if existing {
		return errors.New("restore requires an empty database; existing projects remain in their instance")
	}
	paths, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	for index, path := range paths {
		body, err := migrations.ReadFile(path)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			return fmt.Errorf("restore migration %d: %w", index+1, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO public.schema_migrations(version,checksum) VALUES ($1,$2)`, versions[index].Version, versions[index].SHA256); err != nil {
			return err
		}
	}
	return nil
}

type recoveryConstraint struct{ table, name string }

func prepareRecoveryConstraints(ctx context.Context, tx *sql.Tx) ([]recoveryConstraint, error) {
	rows, err := tx.QueryContext(ctx, `SELECT t.relname,c.conname FROM pg_catalog.pg_constraint c
	 JOIN pg_catalog.pg_class t ON t.oid=c.conrelid JOIN pg_catalog.pg_namespace n ON n.oid=t.relnamespace
	 WHERE n.nspname='public' AND c.contype='f' AND NOT c.condeferrable ORDER BY t.relname,c.conname`)
	if err != nil {
		return nil, err
	}
	var constraints []recoveryConstraint
	for rows.Next() {
		var c recoveryConstraint
		if err := rows.Scan(&c.table, &c.name); err != nil {
			rows.Close()
			return nil, err
		}
		constraints = append(constraints, c)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var ddl strings.Builder
	for _, c := range constraints {
		fmt.Fprintf(&ddl, "ALTER TABLE %s ALTER CONSTRAINT %s DEFERRABLE INITIALLY IMMEDIATE;\n",
			recoveryTableName(c.table), pgx.Identifier{c.name}.Sanitize())
	}
	for _, table := range recoveryTables {
		fmt.Fprintf(&ddl, "ALTER TABLE %s DISABLE TRIGGER USER;\n", recoveryTableName(table))
	}
	ddl.WriteString("SET CONSTRAINTS ALL DEFERRED")
	_, err = tx.ExecContext(ctx, ddl.String())
	return constraints, err
}

func finishRecoveryConstraints(ctx context.Context, tx *sql.Tx, constraints []recoveryConstraint) error {
	if _, err := tx.ExecContext(ctx, `SET CONSTRAINTS ALL IMMEDIATE`); err != nil {
		return fmt.Errorf("validate restored foreign keys: %w", err)
	}
	var ddl strings.Builder
	for _, c := range constraints {
		fmt.Fprintf(&ddl, "ALTER TABLE %s ALTER CONSTRAINT %s NOT DEFERRABLE;\n",
			recoveryTableName(c.table), pgx.Identifier{c.name}.Sanitize())
	}
	for _, table := range recoveryTables {
		fmt.Fprintf(&ddl, "ALTER TABLE %s ENABLE TRIGGER USER;\n", recoveryTableName(table))
	}
	_, err := tx.ExecContext(ctx, ddl.String())
	return err
}

func restoreRecoverySequences(ctx context.Context, tx *sql.Tx, catalog RecoveryCatalog) error {
	ids, err := recoveryIdentities(ctx, tx)
	if err != nil {
		return err
	}
	if (catalog.ProjectID == 0 && len(catalog.Sequences) != len(ids)) || (catalog.ProjectID != 0 && len(catalog.Sequences) != 0) {
		return errors.New("invalid backup sequence catalog")
	}
	for index, id := range ids {
		var maximum int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(`+pgx.Identifier{id.Column}.Sanitize()+`),0) FROM `+recoveryTableName(id.Table)).Scan(&maximum); err != nil {
			return err
		}
		sequence := BackupSequence{Table: id.Table, Value: max(1, maximum), Used: maximum > 0}
		if catalog.ProjectID == 0 {
			sequence = catalog.Sequences[index]
			if sequence.Table != id.Table || sequence.Value < max(1, maximum) || (!sequence.Used && maximum != 0) {
				return errors.New("backup sequence conflicts with restored row IDs")
			}
		}
		if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.setval($1::regclass,$2,$3)`, recoveryTableName(id.Sequence), sequence.Value, sequence.Used); err != nil {
			return err
		}
	}
	return nil
}

func quarantineRestoredWork(ctx context.Context, tx *sql.Tx, catalog RecoveryCatalog, backupID string) error {
	if catalog.ProjectID == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE public.system_meta SET instance_id=$1::uuid WHERE singleton`, catalog.InstanceID); err != nil {
			return err
		}
	}
	hold := `INSERT INTO public.recovery_hold(source_instance,backup_id) VALUES($1::uuid,$2)`
	if slices.Contains(catalog.Tables, "channel_deliveries") {
		// Only the legacy recovery binary restores outbound delivery state.
		hold = `INSERT INTO public.recovery_hold(source_instance,backup_id,outbound_floor)
		 VALUES($1::uuid,$2,(SELECT coalesce(max(id),0) FROM public.inbox_items))`
		if _, err := tx.ExecContext(ctx, `UPDATE public.channel_deliveries SET state='failed' WHERE state IN ('sending','retry')`); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, hold, catalog.InstanceID, backupID); err != nil {
		return err
	}
	if slices.Contains(catalog.Tables, "domain_extensions") {
		if _, err := tx.ExecContext(ctx, `UPDATE public.domain_extensions SET enabled=false,token_hash=NULL,revision=revision+1`); err != nil {
			return err
		}
	}
	if slices.Contains(catalog.Tables, "workbench_triggers") {
		if _, err := tx.ExecContext(ctx, `UPDATE public.workbench_triggers SET enabled=false,next_slot=NULL,revision=revision+1`); err != nil {
			return err
		}
	}
	if slices.Contains(catalog.Tables, "research_plans") {
		if _, err := tx.ExecContext(ctx, `UPDATE public.research_plans SET enabled=false, revision=revision+1`); err != nil {
			return err
		}
	}
	if slices.Contains(catalog.Tables, "research_fires") {
		if _, err := tx.ExecContext(ctx, `
 UPDATE public.research_fires SET state='skipped',reason='restored' WHERE state='waiting';
 UPDATE public.research_call_charges SET state='unknown',finished_at=now() WHERE state='reserved';
 UPDATE public.explorations SET status='paused' WHERE status='open' AND id IN (SELECT exploration_id FROM public.research_fires WHERE exploration_id IS NOT NULL);`); err != nil {
			return err
		}
	}
	if slices.Contains(catalog.Tables, "knowledge_audit_settings") {
		if _, err := tx.ExecContext(ctx, `
		 UPDATE public.knowledge_audit_settings SET on_change=false,manual=false,daily_at=NULL,weekly_at=NULL,revision=revision+1;
		 UPDATE public.knowledge_audit_runs SET state='cancelled',lease=NULL WHERE state IN ('queued','running')`); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `
	 UPDATE public.managed_runners SET revoked_at=coalesce(revoked_at,clock_timestamp()),token_hash=sha256(gen_random_uuid()::text::bytea);
	 UPDATE public.managed_operations SET state='expired',lease_until=NULL,request=NULL WHERE state IN ('queued','leased');
	 UPDATE public.device_operations SET status='unknown' WHERE status='executing';
	 UPDATE public.device_operations SET expires_at=clock_timestamp() WHERE status='prepared';
	 UPDATE public.git_direct_writes SET state=CASE WHEN state='dispatched' THEN 'unknown' ELSE 'revoked' END WHERE state IN ('dispatched','prepared');
	 UPDATE public.mcp_document_approvals SET state='revoked' WHERE state IN ('prepared','dispatched');
	 UPDATE public.run_takeovers SET released_at=clock_timestamp() WHERE released_at IS NULL;
	 UPDATE public.run_control_operations SET state='revoked',revoked_at=clock_timestamp() WHERE state IN ('pending','approved');
	 UPDATE public.model_calls SET state='unknown',reason='restored before settlement' WHERE state='reserved';
	 UPDATE public.run_steps s SET state='pending' FROM public.run_attempts a
	  WHERE (s.project_id,s.run_id,s.step_key)=(a.project_id,a.run_id,a.step_key) AND a.state='running' AND a.effect='file';
	 UPDATE public.run_attempts SET state=CASE WHEN effect='external' THEN 'unknown' ELSE 'interrupted' END WHERE state='running';
	 UPDATE public.runs SET state='paused',desired_state=NULL,plan_lease_until=NULL,revision=revision+1
	  WHERE state IN ('queued','planning','running','evaluating','waiting');
	 UPDATE public.objectives SET state='paused',reason='restored; review prior activity before enabling' WHERE state='active';
	 UPDATE public.memory_settings SET curator_enabled=false,projected_revision=0;
	 UPDATE public.evolution_settings SET enabled=false;
	`)
	return err
}

func ActivateRecovery(ctx context.Context, dsn, backupID string) error {
	pool, err := aegissPool(dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	result, err := pool.ExecContext(ctx, `UPDATE public.recovery_hold SET released_at=clock_timestamp() WHERE singleton AND backup_id=$1 AND released_at IS NULL`, backupID)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return errors.New("backup ID does not match an active recovery hold")
	}
	return nil
}
