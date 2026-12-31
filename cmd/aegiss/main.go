// Command aegiss starts the Aegiss control service.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wingbywings/Aegiss/config"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/dockerproxy"
	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/modelprovider"
	"github.com/wingbywings/Aegiss/internal/projectarchive"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/settings"
	"github.com/wingbywings/Aegiss/internal/toolguard"
	"github.com/wingbywings/Aegiss/internal/websearch"
	"github.com/wingbywings/Aegiss/selfupdate"
	runtimeapi "github.com/wingbywings/Aegiss/server/runtime"
)

// Overridden by the local build script when packaging a specific version.
var version = "dev"

var errShutdown = errors.New("shutdown")

func main() {
	if code, handled := toolguard.BackgroundHelper(os.Args[1:]); handled {
		os.Exit(code)
	}
	if code, handled := dockerproxy.HandleCLI(os.Args[1:]); handled {
		os.Exit(code)
	}
	os.Exit(run())
}

func run() int {
	showVersion := flag.Bool("version", false, "print the build version")
	showSchema := flag.Bool("schema-version", false, "print the embedded migration version")
	probe := flag.Bool("upgrade-check", false, "validate a compatible deployed database and serve read-only")
	addr := flag.String("addr", configuredDefault("AEGISS_LISTEN", "127.0.0.1:8585"), "comma-separated HTTP listen addresses (host:port)")
	data := flag.String("data", configuredDefault("AEGISS_DATA_DIR", filepath.Join(config.BaseDir(), "aegiss-data")), "Aegiss data directory")
	flag.Parse()
	if *showVersion {
		fmt.Printf("Aegiss %s\n", version)
		return 0
	}
	if *showSchema {
		fmt.Println(db.EmbeddedSchemaVersion())
		return 0
	}
	var update selfupdate.State
	if !*probe && os.Getenv("AEGISS_SELFUPDATE") == "1" {
		action, state := selfupdate.Bootstrap()
		if action == selfupdate.Restart {
			return selfupdate.ExitRestart
		}
		update = state
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, shutdown := shutdownContext(sigCtx)
	defer shutdown(errShutdown)
	var restartRequested atomic.Bool
	if err := serve(ctx, *addr, *data, *probe, update.Pending, func() {
		restartRequested.Store(true)
		shutdown(errShutdown)
	}); err != nil {
		log.Printf("Aegiss: %v", err)
		return 1
	}
	if restartRequested.Load() {
		return selfupdate.ExitRestart
	}
	return 0
}

func configuredDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func serve(ctx context.Context, addr, data string, probe, pending bool, onRestart func()) error {
	dsn, _, err := config.PostgresDSN()
	if err != nil {
		return err
	}
	// Reserve every endpoint before starting migrations or dispatching work.
	listeners, err := listenHTTP(addr)
	if err != nil {
		return err
	}
	for _, listener := range listeners {
		defer listener.Close()
	}
	var actualListen []string
	for _, listener := range listeners {
		actualListen = append(actualListen, listener.Addr().String())
	}
	toolguard.SetProtectedLocalPorts(toolguard.CollectProtectedLocalPorts(strings.Join(actualListen, ","), dsn))
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	release, err := db.LockMaintenance(startup, dsn, false)
	if err != nil {
		return err
	}
	defer release()
	if probe || pending {
		if err := db.CheckUpgradeSchema(startup, dsn); err != nil {
			return fmt.Errorf("check paired upgrade schema: %w", err)
		}
	}
	store, err := db.OpenAegissWithUploads(startup, dsn, func(project int64, path string, upload db.ProjectUpload) ([]byte, error) {
		return execution.ReadProjectUpload(data, project, path, upload, resource.MaxSkillArchive)
	})
	if err != nil {
		return err
	}
	defer store.Close()
	status, err := store.SchemaStatus(startup)
	if err != nil {
		return err
	}
	bind := execution.BindWorkspace
	if probe || pending {
		bind = execution.VerifyWorkspace
	}
	if err := bind(data, status.InstanceID); err != nil {
		return fmt.Errorf("bind Aegiss workspace: %w", err)
	}
	if probe || pending {
		inventory, err := db.InspectBackupInventory(startup, dsn, 0)
		if err != nil {
			return err
		}
		if err := execution.VerifyBackupInventory(startup, data, inventory); err != nil {
			return err
		}
	}
	if _, err := store.RecoveryHold(startup); err == nil {
		engine := execution.Engine{Store: store, DataDir: data}
		handler := runtimeapi.NewRecoveryHandler(engine, version)
		return serveHTTP(ctx, listeners, status.Version, handler)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	manager := &runtimeManager{
		file:           settings.File{Dir: data, Instance: status.InstanceID},
		store:          store,
		llmHealth:      execution.NewLLMHealthRegistry(startup, store),
		llmLimiters:    execution.NewLimiterCache(),
		requestRestart: onRestart,
		host:           settings.Values{"AEGISS_LISTEN": addr, "AEGISS_DATA_DIR": data, "AEGISS_CONFIG": config.Path(), "AEGISS_PG_DSN": "configured"},
	}
	runtimeapi.StartLogCapture()
	runtimeapi.AttachLogDB(ctx, store)
	if os.Getenv("AEGISS_SETTINGS_ROOT") == "" {
		manager.host["AEGISS_SETTINGS_ROOT"], _ = filepath.Abs(filepath.Join(config.BaseDir(), "resources"))
	}
	if err := manager.start(startup, probe); err != nil {
		return err
	}
	defer manager.close()
	runtimeCtx, stopRuntime := context.WithCancel(ctx)
	var active atomic.Bool
	active.Store(!probe && !pending)
	var application http.Handler = manager
	if probe || pending {
		readonly := runtimeapi.NewUpgradeHandler(execution.Engine{Store: store, DataDir: data}, version)
		normal := application
		application = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if active.Load() {
				normal.ServeHTTP(w, r)
				return
			}
			readonly.ServeHTTP(w, r)
		})
	}
	engineDone := make(chan struct{})
	go func() {
		defer close(engineDone)
		if probe {
			return
		}
		if pending {
			timer := time.NewTimer(selfupdate.SettleDelay)
			defer timer.Stop()
			select {
			case <-runtimeCtx.Done():
				return
			case <-timer.C:
			}
			health, cancel := context.WithTimeout(runtimeCtx, 5*time.Second)
			defer cancel()
			if err := db.CheckUpgradeSchema(health, dsn); err != nil {
				log.Printf("Aegiss upgrade confirmation: %v", err)
				return
			}
			if err := selfupdate.Confirm(); err != nil {
				log.Printf("Aegiss upgrade confirmation: %v", err)
				return
			}
			active.Store(true)
		}
		manager.auditWG.Go(func() { manager.live.RunMCPDiscovery(runtimeCtx, manager.acquireEngine) })
		execution.RunLive(runtimeCtx, manager.acquireEngine)
	}()
	defer func() {
		stopRuntime()
		<-engineDone
	}()
	return serveHTTP(ctx, listeners, status.Version, application)
}

func listenHTTP(addr string) ([]net.Listener, error) {
	endpoints := strings.Split(addr, ",")
	for i, endpoint := range endpoints {
		endpoints[i] = strings.TrimSpace(endpoint)
		// net.Listen accepts an empty address as a wildcard on a random port.
		if endpoints[i] == "" {
			return nil, errors.New("empty HTTP listen address")
		}
	}
	var listeners []net.Listener
	for _, endpoint := range endpoints {
		listener, err := net.Listen("tcp", endpoint)
		if err != nil {
			for _, opened := range listeners {
				opened.Close()
			}
			return nil, err
		}
		listeners = append(listeners, listener)
	}
	return listeners, nil
}

func serveHTTP(ctx context.Context, listeners []net.Listener, schema int, handler http.Handler) error {
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sb := sandbox.Default(); sb != nil && sb.IsSandboxSourceIP(r.RemoteAddr) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"sandbox_access_forbidden"}`))
			return
		}
		handler.ServeHTTP(w, r)
	})
	httpServer := &http.Server{
		Handler: guarded, ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout: time.Minute,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	exit := make(chan error, len(listeners))
	for _, listener := range listeners {
		go func() { exit <- httpServer.Serve(listener) }()
		log.Printf("Aegiss %s listening on %s (schema %d)", version, listener.Addr(), schema)
	}
	var serveErr error
	select {
	case serveErr = <-exit:
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return errors.Join(serveErr, httpServer.Shutdown(stop))
}

func (v runtimeValues) build(startup context.Context, manager *runtimeManager, gen *generation, prepare func([]db.LLMProfile) error) error {
	store, data := manager.store, manager.file.Dir
	vault, err := credential.FromKey(v.Get("AEGISS_CREDENTIAL_KEY"))
	if err != nil {
		return fmt.Errorf("configure credential vault: %w", err)
	}
	if store != nil && vault != nil && (manager.current == nil || manager.current.engine.MCPVault == nil) {
		if err := store.CheckCredentialVault(startup, vault); err != nil {
			return fmt.Errorf("check credential vault key against existing data: %w", err)
		}
	}
	if store != nil {
		store.SetVault(vault)
	}
	bindings := runtimeapi.ResourceBindings{}
	bindings.ArchiveKey, err = projectarchive.ParseKey(v.Get("AEGISS_PROJECT_ARCHIVE_KEY"))
	if err != nil {
		return err
	}
	gen.resourceErrors = make(map[string]string)
	bindings.Embedding, err = v.configuredEmbedding(store, vault, "AEGISS_EMBEDDING")
	if err != nil {
		gen.warnings = append(gen.warnings, "EMBEDDING")
		gen.resourceErrors["EMBEDDING"] = resource.EmbeddingReason(err)
		log.Printf("Aegiss optional resource warning (embedding): %v", err)
		bindings.Embedding = nil
	} else if bindings.Embedding != nil {
		gen.cleanup = append(gen.cleanup, bindings.Embedding.Close)
	}
	engine, err := v.runtimeEngine(store, data, vault)
	if err != nil {
		return err
	}
	engine.LLMHealth = manager.llmHealth
	engine.LLMLimiters = manager.llmLimiters
	if manager.current != nil {
		engine.Sandbox = manager.current.engine.Sandbox
	} else {
		sbCfg := sandbox.ConfigFromEnv(data, "")
		sb, sbErr := sandbox.New(sbCfg)
		if sbErr != nil {
			gen.warnings = append(gen.warnings, "SANDBOX")
			log.Printf("Aegiss optional resource warning (sandbox): %v", sbErr)
			sb = sandbox.NewFailed(sbCfg, sbErr)
		} else {
			runtimeapi.LoadSandboxOverrides(startup, store, sb)
		}
		sandbox.SetDefault(sb)
		engine.Sandbox = sb
	}
	if manager.current == nil && store != nil {
		if err := runtimeapi.CleanRetiredProjects(startup, engine); err != nil {
			return fmt.Errorf("clean retired project files: %w", err)
		}
	}
	if image := v.Get("AEGISS_PLAYWRIGHT_IMAGE_ID"); image != "" {
		project, _ := strconv.ParseInt(v.Get("AEGISS_PLAYWRIGHT_PROJECT"), 10, 64)
		if engine.Browser, err = execution.OpenBrowserSource(startup, project, image); err != nil {
			gen.warnings = append(gen.warnings, "PLAYWRIGHT")
			log.Printf("Aegiss optional resource warning (browser): %v", err)
			engine.Browser = nil
		} else if entry := v.Get("AEGISS_PLAYWRIGHT_URL"); entry != "" {
			roots, err := v.configuredResourceCA("AEGISS_PLAYWRIGHT_CA_FILE")
			if err != nil {
				gen.warnings = append(gen.warnings, "PLAYWRIGHT")
				log.Printf("Aegiss optional resource warning (browser CA): %v", err)
			} else if engine.BrowserSite, err = resource.OpenBrowserSite(project, entry, strings.Split(v.Get("AEGISS_PLAYWRIGHT_PATHS"), ","), roots); err != nil {
				gen.warnings = append(gen.warnings, "PLAYWRIGHT")
				log.Printf("Aegiss optional resource warning (browser site): %v", err)
				engine.BrowserSite = nil
			} else {
				gen.cleanup = append(gen.cleanup, engine.BrowserSite.Close)
			}
		}
	}
	// An invalid fixed-site binding must not fall back to public navigation.
	if v.Get("AEGISS_PLAYWRIGHT_URL") != "" && engine.BrowserSite == nil {
		engine.Browser = nil
	} else if engine.Browser == nil && v.Get("AEGISS_PLAYWRIGHT_PROJECT") == "" && v.Get("AEGISS_PLAYWRIGHT_IMAGE_ID") == "" {
		engine.Browser = execution.DiscoverBrowser(startup)
		if engine.Browser != nil {
			log.Printf("Playwright CLI ready for public HTTPS tasks (local image %s)", engine.Browser.Identity())
		}
	}
	engine.Memory = &execution.MemoryService{Store: store, DataDir: data, Redactor: engine.ProjectRedactor}
	globalProxy := strings.TrimSpace(v.Get("AEGISS_GLOBAL_PROXY"))
	globalNoProxy := strings.TrimSpace(v.Get("AEGISS_NO_PROXY"))
	if globalProxy != "" {
		if _, pErr := egressproxy.ValidateProxyURL(globalProxy); pErr != nil {
			gen.warnings = append(gen.warnings, "NETWORK")
			gen.resourceErrors["NETWORK"] = "proxy_invalid"
			log.Printf("Aegiss optional resource warning (network proxy): %v", pErr)
			engine.GlobalProxy = egressproxy.Config{NoProxy: globalNoProxy}
		} else {
			engine.GlobalProxy = egressproxy.Config{ProxyURL: globalProxy, NoProxy: globalNoProxy}
		}
	} else {
		engine.GlobalProxy = egressproxy.Config{NoProxy: globalNoProxy}
	}
	wsCfg := websearch.ConfigFromLookup(v.Get)
	if ws, wsErr := websearch.NewClient(wsCfg); wsErr != nil {
		gen.warnings = append(gen.warnings, "WEBSEARCH")
		gen.resourceErrors["WEBSEARCH"] = websearch.Reason(wsErr)
		log.Printf("Aegiss optional resource warning (websearch): %v", wsErr)
		wsCfg.Provider = "disabled"
		engine.WebSearch, _ = websearch.NewClient(wsCfg)
	} else {
		engine.WebSearch = ws
	}
	if engine.WebSearch != nil {
		wsErrs := engine.WebSearch.ProviderErrors()
		for _, p := range []struct{ group, key string }{
			{"WEBSEARCH_TAVILY", "tavily"},
			{"WEBSEARCH_BRAVE", "brave"},
			{"WEBSEARCH_SERPER", "serper"},
			{"WEBSEARCH_SEARXNG", "searxng"},
		} {
			if perr := wsErrs[p.key]; perr != nil {
				gen.warnings = append(gen.warnings, p.group)
				gen.resourceErrors[p.group] = websearch.Reason(perr)
			}
		}
	}
	for _, profile := range []string{"AEGISS_EMBEDDING", "AEGISS_EMBEDDING_STANDBY"} {
		source := bindings.Embedding
		if profile != "AEGISS_EMBEDDING" {
			source, err = v.configuredEmbedding(store, vault, profile)
			if err != nil {
				gen.resourceErrors["EMBEDDING_STANDBY"] = resource.EmbeddingReason(err)
				gen.warnings = append(gen.warnings, "EMBEDDING_STANDBY")
				log.Printf("Aegiss optional resource warning (%s): %v", profile, err)
				source = nil
			} else if source != nil {
				gen.cleanup = append(gen.cleanup, source.Close)
			}
		}
		if source != nil {
			engine.Memory.Profiles = append(engine.Memory.Profiles, source)
		}
	}
	if len(engine.Memory.Profiles) > 0 {
		err := store.EnsureProjectVector(startup)
		bindings.VectorReady = err == nil
		if err == nil {
			err = store.EnsureMemoryVector(startup)
		}
		engine.Memory.VectorReady = err == nil
		if err != nil && !errors.Is(err, db.ErrVectorUnavailable) {
			for _, profile := range engine.Memory.Profiles {
				group := "EMBEDDING"
				if profile != bindings.Embedding {
					group = "EMBEDDING_STANDBY"
				}
				gen.warnings = append(gen.warnings, group)
				gen.resourceErrors[group] = "embedding_database"
			}
			log.Printf("Aegiss optional resource warning (memory vector): %v", err)
		}
	}
	if source := bindings.Embedding; source != nil && bindings.VectorReady {
		if err := store.EnsureKnowledgeVector(startup); err != nil {
			gen.warnings = append(gen.warnings, "EMBEDDING")
			gen.resourceErrors["EMBEDDING"] = "embedding_database"
			log.Printf("Aegiss optional resource warning (knowledge vector): %v", err)
		} else {
			engine.Memory.KnowledgeSource = source
		}
	}
	// Register configured models before resuming work or exposing the new engine.
	if err := prepare(engine.InstanceProfiles); err != nil {
		return err
	}
	bindings.Settings = manager.settings
	bindings.Lookup = v.Get
	bindings.Webhooks = gen.webhooks
	bindings.RequestRestart = manager.requestRestart
	bindings.TrustProxy = envTruthy(os.Getenv("AEGISS_TRUST_PROXY"))
	// Recover tasks once. A settings PATCH may arrive while previous HTTP
	// handlers are still serving SSE connections for the same tasks.
	if manager.live == nil {
		manager.liveCtx, manager.stopLive = context.WithCancelCause(context.Background())
		manager.live = runtimeapi.NewLiveEngine(store, engine, nil)
		if err := manager.live.Coordinator().InitErr; err != nil {
			manager.stopLive(err)
			manager.live = nil
			return fmt.Errorf("initialize approvals: %w", err)
		}
		if engine.Sandbox != nil {
			if engine.Sandbox.Enabled() && store != nil {
				tasks, sessions, ownerErr := store.SandboxOwnerIDs(startup)
				if ownerErr != nil {
					log.Printf("[sandbox] list owners for reconcile: %v", ownerErr)
				} else if recErr := engine.Sandbox.ReconcileOnStartup(startup, tasks, sessions); recErr != nil {
					log.Printf("[sandbox] reconcile on startup: %v", recErr)
				}
			}
			engine.Sandbox.StartBackgroundReaper(manager.liveCtx)
		}
		if recovered := manager.live.RecoverOpen(manager.liveCtx); recovered > 0 {
			log.Printf("[live-engine] recovered %d open exploration(s)", recovered)
		}
		manager.auditWG.Go(func() { manager.live.RunKnowledgeAudits(manager.liveCtx) })
		manager.auditWG.Go(func() { manager.live.RunKnowledgeExtractions(manager.liveCtx) })
		manager.auditWG.Go(func() { manager.live.RunResearchSchedules(manager.liveCtx) })
		manager.auditWG.Go(func() { manager.live.RunExtensionEvents(manager.liveCtx) })
		manager.auditWG.Go(func() { manager.live.RunArtifactGit(manager.liveCtx) })
	}
	if manager.maintenance == nil {
		manager.maintenance = runtimeapi.NewMaintenanceState()
	}
	bindings.Maintenance = manager.maintenance
	gen.initialized = map[string]bool{
		"EMBEDDING": bindings.Embedding != nil, "EMBEDDING_STANDBY": len(engine.Memory.Profiles) > 0 && engine.Memory.Profiles[len(engine.Memory.Profiles)-1] != bindings.Embedding,
		"VECTOR":            bindings.VectorReady,
		"NETWORK":           engine.GlobalProxy.ProxyURL != "",
		"WEBSEARCH":         engine.WebSearch != nil && engine.WebSearch.Enabled(),
		"WEBSEARCH_TAVILY":  engine.WebSearch != nil && engine.WebSearch.ProviderConfigured("tavily"),
		"WEBSEARCH_BRAVE":   engine.WebSearch != nil && engine.WebSearch.ProviderConfigured("brave"),
		"WEBSEARCH_SERPER":  engine.WebSearch != nil && engine.WebSearch.ProviderConfigured("serper"),
		"WEBSEARCH_SEARXNG": engine.WebSearch != nil && engine.WebSearch.ProviderConfigured("searxng"),
	}
	for _, profile := range engine.Memory.Profiles {
		key := "EMBEDDING"
		if profile != bindings.Embedding {
			key = "EMBEDDING_STANDBY"
		}
		if profile.ProjectID == 0 {
			continue
		}
		gen.initialized[key+"_LEGACY"] = true
		if status, err := store.MemorySettings(startup, profile.ProjectID); err == nil {
			gen.initialized[key+"_ACTIVE"] = status.Active.Binding == profile.Binding
		}
	}
	bindings.AppCtx = manager.liveCtx
	bindings.Live = manager.live
	bindings.Broadcaster = manager.live.Broadcaster()
	gen.engine = engine
	gen.handler = runtimeapi.NewAegissHandler(engine, version, vault, bindings)
	return nil
}

type runtimeValues struct{ settings.Values }

func (v runtimeValues) configuredEmbedding(store *db.AegissStore, vault *credential.Vault, prefix string) (*resource.EmbeddingSource, error) {
	endpoint := v.Get(prefix + "_URL")
	if endpoint == "" {
		return nil, nil
	}
	var project int64
	if raw := v.Get(prefix + "_PROJECT"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return nil, resource.EmbeddingError("embedding_legacy")
		}
		project = id
	}
	dimensions, _ := strconv.Atoi(v.Get(prefix + "_DIMENSIONS"))
	roots, err := v.configuredResourceCA(prefix + "_CA_FILE")
	if err != nil {
		return nil, resource.EmbeddingError("embedding_ca")
	}
	key := v.Get(prefix + "_API_KEY")
	var getKey func(context.Context) (*credential.Secret, error)
	if v.Get(prefix+"_CREDENTIAL_ID") != "" || v.Get(prefix+"_CREDENTIAL_VERSION") != "" {
		if project <= 0 || key != "" {
			return nil, resource.EmbeddingError("embedding_legacy")
		}
		getKey, err = v.configuredResourceCredential(store, vault, project, prefix, "embedding.bearer")
		if err != nil {
			return nil, resource.EmbeddingError("embedding_legacy")
		}
	} else if key != "" {
		getKey = func(context.Context) (*credential.Secret, error) { return credential.FromSettings(key), nil }
	}
	return resource.OpenEmbeddingSource(project, endpoint, v.Get(prefix+"_MODEL"), dimensions, roots, v.Get(prefix+"_ALLOW_HTTP") == "1", getKey)
}

func (v runtimeValues) configuredResourceCA(env string) (*x509.CertPool, error) {
	path := v.Get(env)
	if path == "" {
		return nil, nil
	}
	bundle, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the CA file configured by %s", env)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(bundle) {
		return nil, fmt.Errorf("CA file configured by %s contains no PEM certificates", env)
	}
	return roots, nil
}

func (v runtimeValues) configuredResourceCredential(store *db.AegissStore, vault *credential.Vault, project int64, prefix, purpose string) (func(context.Context) (*credential.Secret, error), error) {
	idText, versionText := v.Get(prefix+"_CREDENTIAL_ID"), v.Get(prefix+"_CREDENTIAL_VERSION")
	if idText == "" && versionText == "" {
		return nil, nil
	}
	id, idErr := strconv.ParseInt(idText, 10, 64)
	version, versionErr := strconv.ParseInt(versionText, 10, 64)
	if idErr != nil || versionErr != nil || vault == nil || id <= 0 || version <= 0 {
		return nil, fmt.Errorf("%s requires a pinned vault credential reference", prefix)
	}
	ref := credential.Reference{ProjectID: project, ID: id, Version: version, Purpose: purpose}
	return func(ctx context.Context) (*credential.Secret, error) { return store.ResolveCredential(ctx, vault, ref) }, nil
}

func (v runtimeValues) runtimeEngine(store *db.AegissStore, data string, vault *credential.Vault) (execution.Engine, error) {
	modelStates := settings.ModelStates(v.Values)
	primaryPrefix := "AEGISS_LLM"
	if len(modelStates) > 0 {
		primaryPrefix = "AEGISS_" + modelStates[0].ID
	}
	provider, model, err := modelprovider.Planner(v.Get, primaryPrefix, false)
	if err != nil {
		return execution.Engine{}, fmt.Errorf("configure Aegiss planner: %w", err)
	}
	var models []execution.PlanningModel
	var instances []db.LLMProfile
	var modelDeployment []string
	for _, state := range modelStates {
		prefix := "AEGISS_" + state.ID
		cfg, err := modelprovider.InstanceConfig(v.Get, prefix)
		if err != nil {
			return execution.Engine{}, fmt.Errorf("configure metered planner %s: %w", prefix, err)
		}
		if cfg.Format == "" {
			continue
		}
		name := cfg.Model
		client, err := cfg.NewProvider()
		if err != nil {
			return execution.Engine{}, fmt.Errorf("configure metered planner %s: %w", prefix, err)
		}
		if client == nil {
			continue
		}
		pricing, err := v.configuredModelPricing(prefix)
		if err != nil {
			return execution.Engine{}, err
		}
		for _, existing := range models {
			if existing.Name == name {
				return execution.Engine{}, errors.New("planning model names must be distinct")
			}
		}
		instances = append(instances, db.LLMProfile{
			InstanceModelID: state.ID, Name: name, Model: name, Format: cfg.Provider(), BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Proxy: cfg.Proxy,
			ThinkingType: cfg.ThinkingType, ReasoningEffort: cfg.ReasoningEffort, MaxTokensField: cfg.MaxTokensField, SessionHeaderKey: cfg.SessionHeaderKey,
			Streaming: cfg.Stream, Priced: pricing.Priced, InputMicros: pricing.Input, OutputMicros: pricing.Output, PoolExclude: state.Excluded,
		})
		models = append(models, execution.PlanningModel{InstanceModelID: state.ID, Provider: client, Name: name, Price: pricing, Excluded: state.Excluded, Format: cfg.Provider(), ModelID: name, Stream: cfg.Stream, Priority: -len(models)})
		for _, key := range []string{"_PROVIDER", "_BASE_URL", "_MODEL"} {
			modelDeployment = append(modelDeployment, v.Get(prefix+key))
		}
		for _, key := range []string{"_THINKING_TYPE", "_REASONING_EFFORT", "_MAX_TOKENS_FIELD"} {
			if value := v.Get(prefix + key); value != "" {
				modelDeployment = append(modelDeployment, key+"="+value)
			}
		}
	}
	return execution.Engine{Store: store, MCPVault: vault, DataDir: data, Planner: provider, Model: model, PlanningModels: models, InstanceProfiles: instances, PlanningDeployment: fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(modelDeployment, "\x00")))),
		ProjectRedactor: func(ctx context.Context, project int64) (func(string) string, error) {
			return store.ProjectTextRedactor(ctx, vault, project)
		}}, nil
}

func (v runtimeValues) configuredModelPricing(prefix string) (db.ModelPricing, error) {
	in, out := v.Get(prefix+"_INPUT_MICROS"), v.Get(prefix+"_OUTPUT_MICROS")
	if in == "" && out == "" {
		return db.ModelPricing{}, nil
	}
	input, errIn := strconv.ParseInt(in, 10, 64)
	output, errOut := strconv.ParseInt(out, 10, 64)
	if errIn != nil || errOut != nil || input < 0 || output < 0 || input > 1_000_000 || output > 1_000_000 {
		return db.ModelPricing{}, fmt.Errorf("invalid model pricing for %s", prefix)
	}
	return db.ModelPricing{Priced: true, Input: input, Output: output}, nil
}

// shutdownContext deliberately does not derive from signalCtx. If it did, the
// parent's plain context.Canceled could win the race before the named shutdown
// cause was attached to the runtime context.
func shutdownContext(signalCtx context.Context) (context.Context, context.CancelCauseFunc) {
	ctx, shutdown := context.WithCancelCause(context.Background())
	go func() {
		select {
		case <-signalCtx.Done():
			shutdown(errShutdown)
		case <-ctx.Done():
		}
	}()
	return ctx, shutdown
}
