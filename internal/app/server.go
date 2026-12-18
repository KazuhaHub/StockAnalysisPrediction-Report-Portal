package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/control"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/driver"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/transport"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/batch"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/captcha"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/config"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/notification"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/version"
)

// pdf.html is the only server-side template kept (for PDF export); all pages are rendered by the React SPA (web/dist).
//
//go:embed templates/pdf.html
var tplFS embed.FS

const cookieName = "rp_session"

type Server struct {
	// shareRT is the in-memory state of report share links (ADR 0049): the per-link guard and the two
	// rate limiters. It is created on first use, so a Server needs no constructor for it. shareClock
	// replaces the clock in tests; nil means time.Now.
	shareRT    shareRuntime
	shareClock func() time.Time
	// platformStageJobs holds the background package downloads of the catalogue staging route
	// (app_platform_market_stage_job.go).
	platformStageJobs platformMarketStageJobs
	// platformStageWaitFor overrides how long the staging route waits for a download; zero is the default.
	platformStageWaitFor time.Duration
	// platformBuiltinPublishers and platformOfficialCatalogue are the built-in official sources (doc 189). The
	// production constructor sets them; a bare test Server has none.
	platformBuiltinPublishers []platformBuiltinPublisher
	platformOfficialCatalogue string
	// platformUnclosableInstallLog holds the last error logged for an install the engine could not close.
	platformUnclosableInstallLog atomic.Value

	platformBackendRequests platformDocumentBudget
	platformNetworkRequests platformDocumentBudget
	platformNetworkStreams  platformDocumentBudget
	// platformServiceTasks holds the slots of the session-free task route, one budget per verified installation
	// (app_platform_http.go).
	platformServiceTasks platformInstallationBudgets
	// platformServiceMaterial and platformUnverified keep a forged credential away from the database
	// (app_platform_service_material.go).
	platformServiceMaterial platformServiceMaterialCache
	platformUnverified      platformUnverifiedBudget
	// platformTaskRefusals remembers credentials just refused for their installation's task quota
	// (app_platform_task_refusal.go).
	platformTaskRefusals    platformTaskRefusalCache
	platformBackendEndpoint atomic.Pointer[platformRuntimeEndpoint]
	// platformBackendSend replaces the runner round trip of the backend endpoints. Nil means the real one;
	// tests set it to observe the session the handler hands to the signer.
	platformBackendSend func(ctx context.Context, session platformActorSession, installation string, binding platformBackendRequestBinding, method, path string, body []byte, endpoint platformRuntimeEndpoint) (driver.BackendResponse, error)
	platformTaskBackend func(context.Context, platformTaskLease, string) appplatform.TaskExecutionResult
	// platformImportCheckpoint is the runner seam for the import-checkpoint command; nil selects the
	// transport.
	platformImportCheckpoint platformImportCheckpointExecutor
	// platformMigration is the runner seam for the migration lifecycle; nil selects the transport.
	platformMigration platformMigrationRunner
	// platformReadStartReceipt is the runner seam for the restore-start read-receipt that recovery uses to
	// settle an unknown resume start; nil selects the transport.
	platformReadStartReceipt platformStartReceiptReader
	// platformSettleStart is the runner seam of the settlement of an orphaned update-start; nil selects the
	// transport.
	platformSettleStart platformSettleStartRunner
	// autoRollback is the position the automatic roll back's candidate scan rotates from, and the updates it has
	// already said it skipped (logged once each).
	autoRollback platformAutoRollbackState
	// platformObserveRuntime and platformRecoveryTarget are the runner seams of recovery enrollment
	// and of the resume review; nil selects the local socket. Neither accepts anything a request
	// carries: both read what the runner itself reports.
	platformObserveRuntime func(context.Context, platformRuntimeEndpoint) (platformRuntimeObservation, error)
	platformRecoveryTarget func(context.Context, platformActorSession, platformRuntimeEndpoint) (*platformManagedInstallTarget, error)
	// platformReadManagedRuntime is the runner seam of the profile read behind a managed review and commit;
	// nil selects the local socket.
	platformReadManagedRuntime func(context.Context, platformRuntimeEndpoint, control.Authority) (platformManagedRuntimeObserved, error)
	// platformObserveCapability is the runner seam of the capability policy review: the managed and
	// network profiles and the PRNT0001 answer, as plain data. nil selects the local socket.
	platformObserveCapability func(context.Context, platformActorSession, platformRuntimeEndpoint) (platformCapabilityObservation, error)
	// platformObserveProxy is the runner seam of the proxy review: the PRPX0001 answer. nil selects the
	// local socket.
	platformObserveProxy func(context.Context, platformRuntimeEndpoint) (transport.ProxyRunnerState, error)
	// platformObservePostgres is the runner seam of the network.postgres grant review (doc 178).
	platformObservePostgres func(ctx context.Context, endpoint platformRuntimeEndpoint, needTargets bool) (platformPostgresObservation, error)

	// platformImageDir overrides the directory the managed image stores live under; empty selects the data
	// directory next to the database. platformImageRunner is the runner seam of the blob channel and the
	// load-image effect; nil selects the transport.
	platformImageDir    string
	platformImageOnce   sync.Mutex
	platformImageStore  *platformImageStore
	platformImageRunner platformImageRunner
	// platformLoadCursor rotates the window of the load-image settlement driver.
	platformLoadCursor int
	// The keyset cursors of the settlement drivers that read their candidates in a window (platformKeysetCursor).
	platformHeldStartCursor     platformKeysetCursor
	platformMigrationCursor     platformKeysetCursor
	platformRecoveryStartCursor platformKeysetCursor
	platformRaiseCursor         platformKeysetCursor
	// platformReclaimCursor rotates the window of the image removal step.
	platformReclaimCursor int
	// platformPruneCursor rotates the window of the recovery set pruning step. platformPruneNoted remembers the host
	// operations whose slot exhaustion was already logged, and platformPruneLast is when the idle tick last ran the step.
	platformPruneRunner platformPruneRunner
	platformPruneCursor int
	platformPruneNoted  sync.Map
	platformPruneLast   atomic.Int64
	platformPruneMore   atomic.Bool

	platformInstaller     platformFrontendInstallRuntime
	platformDocuments     platformDocumentBudget
	extensions            extensionRuntime
	mailExecMu            sync.Mutex
	mailExec              *notification.Executor
	notificationTestMu    sync.Mutex
	notificationTestSlots chan struct{}
	cfg                   *config.Config
	st                    *Store
	names                 *Names
	pdf                   *template.Template
	geoUp                 *geoUpdater                                                                // downloads the IP database; the reader notices the new file by itself
	geo                   *geoService                                                                // IP → place for the audit log; nil-safe, empty until a .mmdb is installed
	proxySeen             atomic.Value                                                               // bool: a forwarded request arrived from a peer not in trusted_proxies
	sessionStamps         sessionStampCache                                                          // the last activity stamp seen for each session (read_path.go)
	seenAt                sync.Map                                                                   // username -> time.Time of the last activity stamp WRITTEN (throttle; see touchSeen)
	jobRuns               sync.Map                                                                   // jobID -> *jobRun; shared cancel scope for a job's in-flight runs (ADR 0011)
	itemCancels           sync.Map                                                                   // itemID -> context.CancelFunc; per-row cancel of an in-flight run (ADR 0011)
	buildProv             func(BatchJob, func(runID, convID, taskID string)) (batch.Provider, error) // test seam for the run-item provider; nil → real buildProvider
	schedMu               sync.Mutex                                                                 // serializes scheduleTick (admission + finalize) so ticks can't over-admit or double-finalize (ADR 0004/0011)
	mailFn                func(to []string, subject, htmlBody string) error                          // test seam; nil → real SMTP send
	appTok                *appTokens                                                                 // short-lived scoped tokens for the iframe-app /api/v1 bridge (ADR 0003)
	chatMu                sync.Mutex                                                                 // guards chatLive/chatSeq
	chatLive              map[int64]*chatTurn                                                        // in-flight chat turns; independent ceiling + admin live view (ADR 0012), NOT the run queue
	chatSeq               int64                                                                      // monotonic in-flight chat-turn id
	cleanupMu             sync.Mutex                                                                 // serializes a storage-cleanup pass so the scheduled ticker and a manual "clean now" never overlap (ADR 0017)
	loginThr              *loginThrottle                                                             // per-IP + per-account failed-login rate limiter (brute-force + bcrypt DoS)
	mcpUse                mcpUseTracker                                                              // per-credential last-use throttle and latest source address (mcp_store.go)
	mcpRate               rateLimiter                                                                // per-credential call ceiling on /mcp (mcp_server.go)
	mcpRatePerMin         int                                                                        // per-credential ceiling on /mcp; 0 means the built-in default (mcp_server.go)
	oauth                 oauthMem                                                                   // pending consent requests and authorization codes, in memory by design (oauth.go)
	oauthClientsCap       int                                                                        // the client table bound; zero is oauthClientsMax (a test sets it lower)
	oauthBeforeBind       func()                                                                     // test seam between creating a grant and recording its code
	oauthClock            func() time.Time                                                           // test seam for the OAuth clock; nil is time.Now
	v1Rate                *rateLimiter                                                               // per-source request ceiling on the machine API (limits.go); off until configured
	trustedNets           []*net.IPNet                                                               // reverse proxies allowed to supply the client IP chain
	mermaidCharts         mermaidChartCache                                                          // user-scoped, bounded rendered SVG cache for PDF export (ADR 0020)
	quotes                quoteCache                                                                 // vendor quotes: its OWN bounded LRU + single-flight + upstream ceiling; lazily initialised (quote_cache.go)
	ssoInsecureForTest    bool                                                                       // test-only: permit a plain-http loopback IdP (ADR 0023)
	slackHostForTest      string                                                                     // test-only: permit a plain-http loopback Slack host
	dekOnce               dekCache                                                                   // lazily unwrapped data key for stored auth secrets (ADR 0023)
	captchaSvc            *captcha.Service                                                           // public-form captcha (login / forgot password / registration)
	health                healthCache                                                                // memoized /healthz database verdict, so a public probe cannot be a query amplifier
	releases              releaseCatalog                                                             // GitHub Releases is the sole authority for notes and maturity
	routeTable            []routeRow                                                                 // every registered route and the credential it accepts (routes.go)
	// forecastEval is the prediction ledger's evaluator (ADR 0029 §6): a ticker, a single-flight
	// guard, and two test seams (the clock and the vendor fetch) so its arithmetic and its session
	// rules are testable without a network.
	forecastEval forecastEvaluator
	// The test-only seed drives the real ingest classifier at historical receipt instants.
	// Nil in production; the demo environment must never rewrite trusted receipt time.
	forecastReceiptForTest func() time.Time
	// forecastGroupsCache holds the official (monthly) cells that have matured. A mature cell's
	// inputs are all terminal, so it can never change; that is what makes memoizing it correct
	// rather than just fast. Only monthly mode writes here (plan §7.5).
	forecastGroupsMu    sync.Mutex
	forecastGroupsCache map[string]*forecastCell
	// forecastGroupsGen is bumped by every purge. A cell computed across a purge (a request that
	// missed the cache before an OU delete and stores after it) is dropped rather than kept for the
	// life of the process.
	forecastGroupsGen uint64
	forecastCompute   forecastCompute
	forecastViewers   forecastViewers

	// platformPrincipalRate is the per viewer and installation call ceiling of the app principal
	// directory (app_platform_principals.go).
	platformPrincipalRate rateLimiter

	// platformPublic is the cache, limiters and counters of the anonymous public projection
	// (doc 179). platformPublicFetchHook replaces the runner fetch in tests only.
	platformPublic platformPublicState
	// platformPublicArchiveReads counts the verifications that read a stored release and its archive.
	platformPublicArchiveReads atomic.Int64
	// platformPublicLightReads and platformIngressReads count the session-less authority reads that ran.
	platformPublicLightReads atomic.Int64
	platformIngressReads     atomic.Int64
	platformPublicFetchHook  func(ctx context.Context, a platformPublicAuthority, route appplatform.PublicRoute, query string) (driver.BackendResponse, error)

	// platformIngress is the limiters, nonce cache and counters of authenticated inbound ingress
	// (doc 180). platformIngressForwardHook replaces the runner forward in tests only.
	platformIngress            platformIngressState
	platformIngressForwardHook func(ctx context.Context, l platformIngressLight, body []byte, nonce string, received time.Time) (driver.BackendResponse, error)

	// platformTelemetrySink receives the telemetry log lines of the app platform (app_platform_telemetry.go);
	// nil means the standard logger. Tests only.
	platformTelemetrySink func(line string)

	// platformMachine is the limiters, caches and counters of the machine read API (doc 183).
	// platformMachineReads counts its session-less authority reads; platformMachineFetchHook replaces
	// the runner relay in tests only.
	platformMachine             platformMachineState
	platformMachineReads        atomic.Int64
	platformMachineSupportQuery func(ctx context.Context, e platformRuntimeEndpoint) (transport.MachineSupport, error)
	platformMachineFetchHook    func(ctx context.Context, a platformMachineAuthority, token platformMachineToken, route appplatform.MachineRoute, query string) (driver.BackendResponse, error)

	// forecastSignals holds the reader-surface counters until the hourly flush (forecast_signals.go).
	// forecastSlowGroups overrides the 3 s slow-request threshold; zero means the default.
	forecastSignals    forecastSignals
	forecastSlowGroups time.Duration
	// exports is the data-export task runtime: the wake channel, the cancel handles of the running
	// job and the test seams (export_worker.go).
	exports exportRuntime
}

// statusRecorder records the response status code for use in request logging.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int)        { w.status = code; w.ResponseWriter.WriteHeader(code) }
func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// slowRequest is the latency at which a successful API read becomes worth a log line on its own.
// A page that takes a second is a complaint waiting to happen, and it is the one class of problem
// that leaves no other trace: no error, no audit entry, nothing.
const slowRequest = time.Second

// logMiddleware logs requests: method, status, latency, client address, path.
//
// It used to skip /api/ entirely, with a comment claiming those endpoints "have their own concise
// logs". They do not — a handful of handlers log an event apiece (an ingest, an app install) and the
// rest log nothing at all. So a 500 on an unaudited endpoint left NO trace anywhere: the audit log
// covers mutations it was told about, and reads and failures were invisible.
//
// The reason /api/ was skipped is real though: the SPA polls (home feed, announcements, queue badge)
// on a timer, per open tab, so logging every API request would bury everything else. The rule that
// keeps both properties is to log every API request EXCEPT a fast, successful read — which is
// exactly the polling traffic and nothing else. Errors, every mutation, and anything slow are
// always logged, and nothing that was logged before has stopped being logged.
//
// Static assets and the health probe stay silent: they are high-volume and say nothing.
func (s *Server) logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/assets/") || strings.HasPrefix(p, "/app-assets/") || strings.HasPrefix(p, "/site-assets/") ||
			p == "/healthz" || p == "/favicon.svg" || p == "/favicon.ico" || p == "/manifest.webmanifest" ||
			p == "/pwa-icon" || p == "/sw.js" ||
			// The public projection is anonymous traffic: a log line would carry the visitor's address
			// and query. Its aggregate, address-free summary is the audit record (doc 179 section 5).
			strings.HasPrefix(p, "/public/apps/") ||
			// Machine reads carry a bearer token and come from a workflow engine's address: the same
			// rule, and the Authorization header is never logged (doc 183 section 6.2).
			strings.HasPrefix(p, "/machine/") ||
			// Inbound ingress is machine traffic from senders the Portal does not know: the same rule.
			strings.HasPrefix(p, "/ingress/apps/") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		took := time.Since(start)
		if !worthLogging(p, r.Method, sw.status, took) {
			return
		}
		path, _ := url.QueryUnescape(r.URL.RequestURI())
		// The client address, resolved through the same trusted-proxy rules the rate limiter and the
		// audit log use — so a reverse-proxied deployment logs the visitor rather than the gateway,
		// and an untrusted upstream cannot claim to be someone else.
		log.Printf("%-4s %3d %7s  %-15s %s", r.Method, sw.status, took.Round(time.Millisecond).String(),
			clientIP(r, s.trustedNets), path)
	})
}

// worthLogging decides whether one finished request earns a line. Split out because it is the whole
// policy, and a policy buried in an if-chain inside a middleware is one nobody can test.
func worthLogging(path, method string, status int, took time.Duration) bool {
	if status >= 400 || took >= slowRequest {
		return true // a failure or a slow request is always worth a line, whatever it was
	}
	if !strings.HasPrefix(path, "/api/") {
		return true // page loads are low-volume; they were logged before and still are
	}
	// A fast, successful API read is the SPA's own polling. Everything else on /api/ — every
	// mutation included — is a thing somebody did.
	return method != http.MethodGet && method != http.MethodHead
}

// RunServer loads config, opens the store, bootstraps first-run state, wires the
// HTTP routes, and serves until it errors. The CLI (cmd/report-portal) calls this.
func RunServer(cfgPath string) {
	if err := validateForecastDemoClock(); err != nil {
		log.Fatal(err)
	}
	cfg, err := config.EnsureConfig(cfgPath)
	if err != nil {
		log.Fatalf("load config %s: %v", cfgPath, err)
	}
	if err := validateSessionSecret(cfg.SecretKey); err != nil {
		log.Fatalf("config: %v", err)
	}
	trustedNets, err := parseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		log.Fatalf("config: trusted_proxies: %v", err)
	}
	if trustsEverything(trustedNets) {
		// Loud, because it is correct exactly once — behind a listener nothing but the proxy can
		// reach — and an operator who set it for a Docker network and later published the port
		// would have no other reminder that any caller can now claim any address.
		log.Printf("WARNING: trusted_proxies is set to trust EVERY upstream. " +
			"Any caller can then claim any address via X-Forwarded-For, which spoofs the rate " +
			"limiter and the audit log. Only safe when the listen port is unreachable except " +
			"through your proxy.")
	}
	// Said before anything else touches the database, because it is about the file the operator is
	// most likely to have copied into place by hand.
	if msg := config.WarnIfWorldReadable(cfgPath); msg != "" {
		log.Print(msg)
	}
	if err := os.MkdirAll(config.DirOf(cfg.DBPath), 0o755); err != nil {
		log.Fatal(err)
	}
	st, err := OpenStore(cfg.DBDriver, cfg.DBSource())
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	if st.CountUsers() == 0 { // first run with no accounts → generate a random admin and print it to the terminal
		pw := randPassword(14)
		h, _ := bcrypt.GenerateFromPassword([]byte(pw), 12)
		if err := st.UpsertUser(User{Username: "admin", PasswordHash: string(h), Role: "admin"}); err != nil {
			log.Fatalf("create initial admin: %v", err)
		}
		bar := strings.Repeat("=", 52)
		log.Printf("\n%s\n  first run: created admin account\n    username: admin\n    password: %s\n  log in and change the password in Users soon.\n%s", bar, pw, bar)
	}
	s := &Server{cfg: cfg, st: st, appTok: newAppTokens(30 * time.Minute), loginThr: newLoginThrottle(), v1Rate: newRateLimiter(),
		trustedNets: trustedNets, captchaSvc: captcha.New(),
		platformBuiltinPublishers: platformOfficialPublishers, platformOfficialCatalogue: platformOfficialCatalogueURL}
	configurePlatformRuntimeEndpoint(s)
	// The failed-login ceiling and its window are settings (limits.go); handing the throttle the
	// reader rather than the numbers is what makes a change on the settings page apply to the next
	// attempt instead of at the next restart.
	s.loginThr.limits = s.loginLimits
	// The lockout is the same shape: a reader, so turning it on or off takes effect on the next
	// attempt rather than at the next restart.
	s.loginThr.lockout = s.loginLockout
	publicVendorScheduler.configure(s.vendorPolicies())
	s.names = LoadNames(config.DirOf(cfg.DBPath), st)
	s.geo = newGeoService(config.DirOf(cfg.DBPath))
	s.geo.st = st
	s.geoUp = newGeoUpdater(s.geo, st, s.ssoClient)
	go s.geoUp.autoLoop() // refreshes on a timer; MaxMind's licence requires a refresh every 30 days
	s.names.ensureFull()  // if the full list is missing, do a best-effort background fetch once
	s.parseTemplates()

	if len(st.TypeConfigs()) == 0 { // on first run, seed our real report types so the Types page isn't empty
		n := seedDefaultTypes(st)
		log.Printf("seeded %d default report types", n)
	}

	if len(st.KindColors()) == 0 { // on first run, seed the shipped kind→color mapping (admin-editable afterward)
		n := seedDefaultKindColors(st)
		log.Printf("seeded %d default kind colors", n)
	}

	// Account names are folded from here on, but a database written before that may already hold a
	// pair. They share one read principal, so each sees what the other was granted — say it out loud
	// rather than let an admin find out through the reports. Not fatal: refusing to start over data
	// the portal itself created would be the worse failure.
	if dupes := st.CaseVariantUsernames(); len(dupes) > 0 {
		log.Printf("WARNING: %d username(s) exist in more than one capitalisation (%s). "+
			"Accounts differing only by case share one read principal and can see each other's "+
			"reports — rename or delete all but one of each.", len(dupes), strings.Join(dupes, ", "))
	}

	// Bundled Dify adapter (docs/adr/0006-dify-native.md): a marker plugin every Dify
	// target references, so admins configure a workflow by pasting its API key — no
	// manifest import needed.
	if _, ok := st.GetPlugin(difyPluginSlug); !ok {
		st.UpsertPlugin(difyPluginSlug, "Dify Workflow", "1.0.0", "{}", "bundled")
	}

	// Benchmark schedule (P4). Promotion first: a due change makes the active value true, and then
	// reconciliation compares it with what the current cohort was frozen with. Both are idempotent and
	// audit as `system`; in a normal boot reconciliation is a no-op.
	s.promoteForecastBench(time.Now())
	if err := s.reconcileForecastBench(time.Now()); err != nil {
		log.Printf("forecast bench: reconcile: %v", err)
	}
	// The pre-P1 evaluator refused every mark on its first tick before S0. Those refusals carry an
	// attempt that never happened; repair them once, before the loop can act on them.
	s.runForecastRepair()

	stopNotifications := s.startNotificationRuntime()
	// The platform's operation engine: the frontend scheduler always, and, when a runner endpoint was bound
	// above, the engine that runs managed installs, updates, repairs, enables, delete-data, uninstalls, restores,
	// recovery imports and resumes, their settlements and image reclaim (docs/app-platform/114).
	stopAppInstalls := s.startPlatformFrontendInstallService()
	s.resumeBatchJobs()                // requeue items left in-flight by a restart and relaunch running jobs
	go s.platformServiceMaterialLoop() // keep the task route's verification material warm for every ready installation
	go s.scheduleLoop()                // release one-shot 定时 jobs when their run_at passes (ADR 0007)
	go s.cleanupLoop()                 // run the admin-configured storage-retention pass on its cadence (ADR 0017)
	go s.recurringLoop()               // fire recurring tasks into the run queue on their cadence (ADR 0018)
	go s.authSweepLoop()               // drop expired pending logins + SAML replay entries (ADR 0023)
	go s.announcementExpiryLoop()      // switch off announcements whose end time has passed (ADR 0025)
	// The forecast evaluator (ADR 0029 §6). The loop checks its own switch every tick, so this starts
	// a goroutine that does nothing at all until an admin turns it on — which is the same shape
	// geo_update.go uses, and the reason the switch can be a setting rather than a build flag.
	go s.forecastEval.loop(s)
	// The watchdog is its own goroutine on purpose: the failure it exists to report is the evaluator
	// having stopped, which it could not do from inside that loop.
	go s.forecastWatchdog()
	go s.forecastViewerLoop()
	go s.forecastSignalsLoop()
	go s.platformPublicSummaryLoop()  // writes the public projection traffic windows that have ended
	go s.platformMachineSummaryLoop() // writes the machine read traffic windows that have ended
	go s.platformIngressSummaryLoop() // writes the ingress traffic windows that have ended
	s.wireExportCleanup()
	s.exportRecover()        // return jobs a restart interrupted to the queue before the worker starts
	s.platformImageRecover() // drop what a crash left in the managed image stores before any operation uses them
	// Seed or complete the built-in publisher on an initialized deployment; a failure leaves trust as it was.
	if err := s.ensurePlatformBuiltinTrust(context.Background()); err != nil {
		log.Printf("app platform: built-in publisher check failed: %v", err)
	}
	go s.exportLoop() // the data-export task worker and its hourly expiry sweep (ADR 0045)

	mux := http.NewServeMux()
	s.wireRoutes(mux)

	log.Printf("report-portal %s | listen %s | db %s | reports:%d", version.String(), cfg.Listen, cfg.DBDriver, st.CountNew())
	// Explicit timeouts so a slow/idle client can't pin a goroutine+FD indefinitely (Slowloris).
	// ReadHeaderTimeout bounds header dribble; IdleTimeout reaps idle keep-alives. ReadTimeout and
	// WriteTimeout are deliberately left 0 (unbounded): SSE run/chat streams and PDF/zip exports are
	// long-lived on the write side, and app-zip/asset uploads can be slow on the read side — each is
	// bounded by its own MaxBytesReader / context deadline instead.
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           s.logMiddleware(gzipMiddleware(securityHeadersMiddleware(mux))),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	serve(srv, st, stopAppInstalls, stopNotifications, s.stopTransactionalMail, s.stopPlatformPublic, s.stopPlatformIngress, s.stopPlatformMachine, s.stopPlatformStageJobs)
}

// shutdownGrace bounds how long a stop waits for requests already in flight. Deliberately shorter
// than the compose file's stop_grace_period, so the portal's own ending is the one that happens
// rather than a SIGKILL arriving in the middle of it.
//
// Long enough for a PDF export or a report upsert to finish; not long enough to wait out an SSE
// stream, which by construction never ends on its own. Those are closed at the deadline.
const shutdownGrace = 10 * time.Second

// serve runs the HTTP server until SIGINT or SIGTERM, then stops taking new connections and lets the
// requests already in flight finish.
//
// Without this, `docker compose restart`, a rolling update and Ctrl-C all cut every open response
// mid-body: a report upsert answered with a truncated JSON body the caller has to guess about, an
// export half-written, an audit entry that may or may not have been recorded.
//
// The background loops (scheduling, cleanup, recurring tasks, the auth sweep) are NOT drained. They
// are tickers doing whole units of work, and a batch run interrupted by a restart is already the
// case ADR 0015 exists for — the next boot reconciles it from the queue rather than trusting that
// the previous process finished anything. Waiting on them would trade that guarantee for a slower
// stop and no more safety.
func serve(srv *http.Server, st *Store, stops ...func(context.Context)) {
	// Registered BEFORE the listener starts. The other order has a window — short, but real — in
	// which the process is already serving and a SIGTERM still has its default disposition, which is
	// to die on the spot: the exact ungraceful stop this function exists to prevent.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)

	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()

	select {
	case err := <-errc:
		// The listener failed to start (a port already taken is the usual one), which is fatal and
		// has nothing to do with shutting down.
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
		return
	case sig := <-stop:
		log.Printf("shutting down on %v; finishing in-flight requests (up to %s)", sig, shutdownGrace)
	}

	ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		// The deadline passed with connections still open — an SSE stream, or a client that stopped
		// reading. Close them: the alternative is hanging until the orchestrator's own patience runs
		// out and it sends SIGKILL, which is the ungraceful stop this exists to avoid.
		log.Printf("shutdown: %v; closing remaining connections", err)
		srv.Close()
	}
	// Last, and after the handlers are done: closing it earlier would fail the very requests the
	// grace period was granted for.
	workerCtx, workerCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer workerCancel()
	for _, stop := range stops {
		stop(workerCtx)
	}
	if err := st.Close(); err != nil {
		log.Printf("closing the database: %v", err)
	}
	log.Printf("stopped")
}

// securityHeadersMiddleware supplies browser defenses consistently for JSON, downloads,
// static assets, and error responses. Route-specific CSP headers remain authoritative because
// handlers can overwrite the default-free header set below.
func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		// Everything under /api/ and /report/ is answered against a session cookie and is
		// specific to that user. A response carrying no Cache-Control leaves the decision to
		// whatever cache is in the path — a browser's heuristics, or the reverse proxy an
		// operator has put in front of this binary — so say it outright rather than rely on
		// nobody having enabled one. Set before the handler runs, so a handler with its own
		// considered answer (the SSE stream, a token response) still overrides it.
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/report/") || r.URL.Path == "/mcp" {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// validateSessionSecret rejects missing, example, and undersized keys before the server starts.
// A known or guessable key lets an attacker forge an administrator session because the cookie is
// intentionally stateless. The generated default is 32 random bytes encoded as 64 hex digits.
func validateSessionSecret(secret string) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return fmt.Errorf("secret_key is empty; remove a missing config file to generate a random one")
	}
	if secret == "replace-with-a-long-random-string" {
		return fmt.Errorf("secret_key still has the public example value; generate one with `openssl rand -hex 32`")
	}
	if len(secret) < 32 {
		return fmt.Errorf("secret_key must contain at least 32 characters of random data")
	}
	return nil
}

// handleHealthz is the public, unauthenticated liveness probe. It returns nothing but liveness —
// no data counts (business volume) and no build identity (version/commit), both of which would
// help an anonymous scanner fingerprint the instance. Ops read the build from /api/version (which
// requires a session) or the server logs.
// handleVersion returns build identity for the signed-in app footer. It is session-gated
// (registered behind requireUserJSON) precisely so version/commit are NOT exposed to anonymous
// callers: commit especially pins the exact public source, making CVE fingerprinting trivial.
//
// It also carries the effective update-prompt policy, so the poll that already tells an open tab a
// deploy landed also tells it how hard the portal is insisting — an admin escalating the policy
// reaches a tab nobody has reloaded.
func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request, user string) {
	policy := s.updatePromptPolicy()
	clientPolicy := policy
	automatic := policy == policyAutomatic
	// Bundles released before automatic mode cannot refresh themselves. Give them the persistent
	// banner fallback; current bundles read the explicit flag and refresh themselves.
	if automatic {
		clientPolicy = policyPersistent
	}
	writeJSON(w, map[string]any{
		"version":            version.Version,
		"commit":             version.Commit,
		"buildDate":          version.BuildDate,
		"updatePromptPolicy": clientPolicy,
		"automaticUpdate":    automatic,
	})
}

// AddUser creates or updates an account from the CLI (lockout fallback).
func AddUser(cfgPath, name, pw string, admin bool) error {
	if err := validateNewPassword(pw); err != nil {
		return err
	}
	c, err := config.EnsureConfig(cfgPath)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	os.MkdirAll(config.DirOf(c.DBPath), 0o755)
	st, err := OpenStore(c.DBDriver, c.DBSource())
	if err != nil {
		return err
	}
	defer st.Close()
	h, _ := bcrypt.GenerateFromPassword([]byte(pw), 12)
	role := "user"
	if admin {
		role = "admin"
	}
	// This is the lockout fallback, so it must not refuse — but it still folds, or an admin
	// recovering access as "Admin" would create a second account beside the real one.
	return st.UpsertUser(User{Username: normalizeUsername(name), PasswordHash: string(h), Role: role})
}

// RecomputeKinds opens the store and re-derives every report's top-level kind with
// the current taxonomy rules (returns rows updated). Behind the `recompute-kinds` CLI.
func RecomputeKinds(cfgPath string) (int, error) {
	c, err := config.EnsureConfig(cfgPath)
	if err != nil {
		return 0, err
	}
	st, err := OpenStore(c.DBDriver, c.DBSource())
	if err != nil {
		return 0, err
	}
	defer st.Close()
	return st.RecomputeKinds()
}

// FreezeReportNames snapshots the current name onto every un-named report row so a later
// rename never rewrites history (run once after backfilling stock names; idempotent).
func FreezeReportNames(cfgPath string) (int64, error) {
	c, err := config.EnsureConfig(cfgPath)
	if err != nil {
		return 0, err
	}
	st, err := OpenStore(c.DBDriver, c.DBSource())
	if err != nil {
		return 0, err
	}
	defer st.Close()
	return st.FreezeReportNames()
}

// FetchNames fetches the full A-share name list to <data-dir>/names.json and
// returns the count and the written path.
func FetchNames(cfgPath string) (int, string, error) {
	dir := "data"
	if c, err := config.EnsureConfig(cfgPath); err == nil {
		dir = config.DirOf(c.DBPath)
	}
	n, err := FetchNamesToFile(dir)
	return n, dir + "/names.json", err
}

// randPassword generates a random password (excluding easily confused characters 0/O/1/l/I).
func randPassword(n int) string {
	const cs = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		for i := range b {
			b[i] = cs[i%len(cs)]
		}
		return string(b)
	}
	for i := range b {
		b[i] = cs[int(b[i])%len(cs)]
	}
	return string(b)
}

// randToken generates an ingest API token (48 hex digits).
func randToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------- Templates ----------

// parseTemplates parses only the PDF export template (pages are handled by the React SPA).
func (s *Server) parseTemplates() {
	funcs := template.FuncMap{
		"safe": func(s string) template.HTML { return template.HTML(s) },
		"trunc10": func(s string) string {
			if len(s) >= 10 {
				return s[:10]
			}
			return s
		},
	}
	s.pdf = template.Must(template.New("pdf.html").Funcs(funcs).ParseFS(tplFS, "templates/pdf.html"))
}

// ---------- Session / auth ----------

// defaultSessionTTL is how long a portal session lasts on a portal that has not said otherwise.
// The lifetime in force is s.sessionTTL() (limits.go), which reads the setting and falls back to
// this; an SSO provider may shorten it further for its own users (session_hours), which is why
// signing takes a duration at all.
const defaultSessionTTL = 7 * 24 * time.Hour

// setSessionCookie is the ONE place a portal session cookie is minted. Four call sites used to spell
// the flags out by hand — password login, the 2FA second leg, the passkey second leg and SSO — and a
// single one of them forgetting HttpOnly or Secure is a session-theft bug that no test would notice.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, u User) bool {
	return s.setSessionCookieFor(w, r, u, s.sessionTTL())
}

func (s *Server) setSessionCookieFor(w http.ResponseWriter, r *http.Request, u User, ttl time.Duration) bool {
	if ttl <= 0 {
		ttl = s.sessionTTL()
	}
	return s.newManagedSession(w, r, u, time.Now().Add(ttl).Unix(), "")
}

func encodeSessionMessage(msg string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(msg))
}

func (s *Server) signUserFor(u User, ttl time.Duration) string {
	if ttl <= 0 {
		ttl = s.sessionTTL()
	}
	exp := time.Now().Add(ttl).Unix()
	msg := fmt.Sprintf("v1|%s|%d|%d", u.Username, u.SessionRev, exp)
	sig := s.hmac(msg)
	return encodeSessionMessage(msg) + "." + sig
}

func (s *Server) hmac(msg string) string {
	m := hmac.New(sha256.New, []byte(s.cfg.SecretKey))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Server) verify(cookie string) (string, int64) {
	parts := strings.SplitN(cookie, ".", 2)
	if len(parts) != 2 {
		return "", 0
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", 0
	}
	msg := string(raw)
	if !hmac.Equal([]byte(s.hmac(msg)), []byte(parts[1])) {
		return "", 0
	}
	expSep := strings.LastIndex(msg, "|")
	if expSep < 0 {
		return "", 0
	}
	exp, err := strconv.ParseInt(msg[expSep+1:], 10, 64)
	if err != nil || time.Now().Unix() >= exp {
		return "", 0
	}
	if strings.HasPrefix(msg, "v2|") {
		idSep := strings.LastIndex(msg[:expSep], "|")
		if idSep < 3 {
			return "", 0
		}
		id := msg[idSep+1 : expSep]
		revSep := strings.LastIndex(msg[:idSep], "|")
		if revSep < 3 {
			return "", 0
		}
		user := msg[3:revSep]
		rev, err := strconv.ParseInt(msg[revSep+1:idSep], 10, 64)
		if err != nil || s.st == nil {
			return "", 0
		}
		var n int
		if err := s.st.readScan(`SELECT COUNT(*) FROM user_sessions WHERE id=? AND username=? AND revision=? AND expires_at=? AND revoked=0`, []any{id, user, rev, exp}, func(scan func(...any) error) error { return scan(&n) }); err != nil || n != 1 {
			return "", 0
		}
		return user, rev
	}
	// Cookies issued before session revisions used "username|expiry". Keep them valid at
	// revision zero so this additive change does not force a logout or rewrite stored state.
	// A later password change increments session_rev and invalidates them normally.
	if !strings.HasPrefix(msg, "v1|") {
		return s.verifyLegacy(msg[:expSep], 0, cookie, exp)
	}
	revSep := strings.LastIndex(msg[:expSep], "|")
	if revSep < len("v1|") {
		return "", 0
	}
	rev, err := strconv.ParseInt(msg[revSep+1:expSep], 10, 64)
	if err != nil || rev < 0 {
		return "", 0
	}
	return s.verifyLegacy(msg[len("v1|"):revSep], rev, cookie, exp)
}

// ownerTokenPrefix tags the report-attribution token so it can never be confused with a session
// cookie ("v1|") signed by the same secret.
const ownerTokenPrefix = "ot1"

// ownerTokenTTL is how long an attribution token stays valid. It bounds how late a workflow may echo
// the token to the ingest, and the token's issue instant is read back as its expiry minus this, so a
// change to it shifts that derived instant for tokens already in flight.
const ownerTokenTTL = 7 * 24 * time.Hour

// hasSigningKey reports whether the portal has a secret to sign with. An HMAC over an empty key is
// well formed and verifiable by anyone who holds the same empty key, so a token minted or accepted
// without a key would attribute nothing and prove nothing. The startup check (validateSessionSecret)
// makes the empty key unreachable in production; attribution now rides on a token for every run, so
// the token paths state the condition themselves instead of assuming it. A server with no
// configuration object at all (most test servers) has no key either.
func (s *Server) hasSigningKey() bool { return s.cfg != nil && s.cfg.SecretKey != "" }

// mintOwnerToken produces a signed, opaque attribution token naming WHO asked for a run: the person
// and, when they have one, their OU. It is injected into the Dify run inputs of every run that has a
// submitter and echoed back at ingest, so a report's attribution is decided by the portal's
// secret_key and never by a client-supplied field (ADR 0022 R1, amended by P39b). It returns "" when
// there is nothing to name or no key to sign with; the run then simply carries no token and its
// report stays unattributed.
//
// It carries the person, not only the OU, because under per-person visibility (ADR 0024) the OU
// alone cannot identify a reader — and without the person, the requester could not read the very
// report their own run produced.
func (s *Server) mintOwnerToken(ou int64, user string) string {
	if !s.hasSigningKey() || (ou == 0 && user == "") {
		return ""
	}
	exp := time.Now().Add(ownerTokenTTL).Unix()
	msg := fmt.Sprintf("%s|%d|%s|%d", ownerTokenPrefix, ou, user, exp)
	return encodeSessionMessage(msg) + "." + s.hmac(msg)
}

// ownerClaims is what a verified attribution token says: the OU and the person the run belonged to,
// and when the token was minted.
type ownerClaims struct {
	OU   int64
	User string
	// IssuedAt is the expiry less ownerTokenTTL. A person is named by the account that existed at
	// this instant, which lets the ingest tell that account from a later one that reused the name.
	IssuedAt time.Time
}

// ownerFromToken verifies an attribution token and returns the OU and person it carries. ok=false
// for an empty, malformed, tampered, expired, or foreign (wrong-prefix) token, and for any token at
// all when the portal has no signing key (see hasSigningKey) — the caller then leaves the report
// unattributed, which fails closed for scoped viewers.
func (s *Server) ownerFromToken(tok string) (ou int64, user string, ok bool) {
	c, ok := s.parseOwnerToken(tok)
	return c.OU, c.User, ok
}

// parseOwnerToken is ownerFromToken with everything the token says, for the one caller (ingest)
// that also needs to know when it was minted.
func (s *Server) parseOwnerToken(tok string) (ownerClaims, bool) {
	if !s.hasSigningKey() {
		return ownerClaims{}, false
	}
	parts := strings.SplitN(tok, ".", 2)
	if len(parts) != 2 {
		return ownerClaims{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ownerClaims{}, false
	}
	msg := string(raw)
	if !hmac.Equal([]byte(s.hmac(msg)), []byte(parts[1])) {
		return ownerClaims{}, false
	}
	// The message is "ot1|<ou>|<person>|<expiry>". The person is free text (a local account may be
	// named with the separator itself), so the fixed fields are read from both ends and the person is
	// everything between them, as verify() does for session cookies. Reading by a plain split would
	// leave every such person's runs unattributed, with no error anywhere.
	rest, found := strings.CutPrefix(msg, ownerTokenPrefix+"|")
	if !found {
		return ownerClaims{}, false
	}
	ouEnd, expSep := strings.Index(rest, "|"), strings.LastIndex(rest, "|")
	if ouEnd < 0 || expSep <= ouEnd {
		return ownerClaims{}, false
	}
	exp, err := strconv.ParseInt(rest[expSep+1:], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return ownerClaims{}, false
	}
	ou, err := strconv.ParseInt(rest[:ouEnd], 10, 64)
	if err != nil || ou < 0 {
		return ownerClaims{}, false
	}
	user := rest[ouEnd+1 : expSep]
	if ou == 0 && user == "" {
		return ownerClaims{}, false
	}
	return ownerClaims{OU: ou, User: user, IssuedAt: time.Unix(exp, 0).Add(-ownerTokenTTL)}, true
}

// currentActiveUser returns the logged-in user only if the account still exists and
// is enabled, so disabling an account takes effect immediately — even for a session
// whose cookie is still valid.
func (s *Server) currentActiveUser(r *http.Request) string {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	user, rev := s.verify(c.Value)
	if user == "" {
		return ""
	}
	usr := s.st.GetUser(user)
	if usr == nil || !usr.Active || s.accountExpired(usr) || usr.SessionRev != rev {
		return ""
	}
	if id := sessionID(r); id != "" {
		now := time.Now().Unix()
		stale := now - int64(lastSeenInterval.Seconds())
		// The stamp is due once per interval, but the UPDATE used to be issued on every request, a write
		// statement that matched nothing and still queued for the writer connection. The read says
		// whether it is due; the UPDATE keeps its own condition, so two requests racing past the read
		// still stamp once.
		// The answer is remembered in memory (sessionStamps), so the requests between two stamps do not read it.
		if !s.sessionStamps.fresh(id, stale) {
			var seen int64
			if err := s.st.readQueryRow(`SELECT last_seen FROM user_sessions WHERE id=? AND username=?`, id, user).Scan(&seen); err == nil {
				// A stamp is remembered only once it is known to be written: after a failed UPDATE the next
				// request reads and tries again.
				if seen >= stale {
					s.sessionStamps.set(id, seen)
				} else if _, err := s.st.exec(`UPDATE user_sessions SET last_seen=? WHERE id=? AND username=? AND last_seen<?`, now, id, user, stale); err == nil {
					s.sessionStamps.set(id, now)
				}
			}
		}
	}
	return user
}

// accountExpired reports whether a user's validity cutoff has passed. The cutoff is a panel-tz
// civil date and the account stays valid THROUGH that whole day, so it is expired only once the
// panel-tz civil date is strictly after it (ISO dates compare lexicographically = chronologically).
// "" = never expires. Enforced at login (apiLogin) and on every request here (ADR 0022 R4).
func (s *Server) accountExpired(u *User) bool {
	if u == nil || u.ExpiresAt == "" {
		return false
	}
	today := time.Now().In(s.panelLocation()).Format("2006-01-02")
	return today > u.ExpiresAt
}

func (s *Server) isAdmin(user string) bool {
	u := s.st.GetUser(user)
	return u != nil && can(u.Role, PermManage)
}

// hasPerm reports whether the logged-in user's role holds a permission.
func (s *Server) hasPerm(user, perm string) bool {
	u := s.st.GetUser(user)
	return u != nil && can(u.EffRole(), perm)
}

type handler func(http.ResponseWriter, *http.Request, string)

func (s *Server) requireUser(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentActiveUser(r)
		if u == "" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		// The report pages are inside the same wall as the API: a mandated account is sent to the
		// account page rather than shown a report it should not be reading yet.
		if !s.gateEnrolmentPage(w, r, u) {
			return
		}
		h(w, r, u)
	}
}

// ---------- Login ----------

// ---------- List ----------

func (s *Server) filtersFrom(r *http.Request) (Filters, string, int, int) {
	q := r.URL.Query()
	f := Filters{
		Q: strings.TrimSpace(q.Get("q")), Scope: q.Get("scope"), Symbol: q.Get("symbol"),
		Kind: q.Get("kind"), Version: strings.TrimSpace(q.Get("version")),
		DateFrom: q.Get("date_from"), DateTo: q.Get("date_to"),
		Sort: q.Get("sort"),
	}
	// One report type stays the plain equality it always was; several are "any of" (ADR 0055).
	var rtypes []string
	for _, rt := range q["rtype"] {
		if rt = strings.TrimSpace(rt); rt != "" && len(rtypes) < homeViewMaxTypes {
			rtypes = append(rtypes, rt)
		}
	}
	if len(rtypes) == 1 {
		f.RType = rtypes[0]
	} else if len(rtypes) > 1 {
		f.RTypes = rtypes
	}
	// A date preset counts days in the panel timezone, today included, and wins over a range.
	if days, err := strconv.Atoi(q.Get("days")); err == nil && homeDatePresets[days] {
		today, _ := time.Parse(time.DateOnly, s.panelToday())
		f.DateFrom, f.DateTo = today.AddDate(0, 0, 1-days).Format(time.DateOnly), ""
	}
	src := q.Get("src")
	if src == "" {
		src = "all"
	}
	size, _ := strconv.Atoi(q.Get("size"))
	if size != 15 && size != 30 && size != 50 {
		size = 30
	}
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	return f, src, size, page
}

// ---------- run detail ----------

func (s *Server) runMembers(r *http.Request, user, key string) []Rep {
	var members []Rep
	if !strings.Contains(key, "|") {
		// A "|"-less key is a thematic report's group key, which gkey() renders as its bare id.
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			return nil
		}
		if rep := s.loadRep(r, user, id); rep != nil {
			members = []Rep{*rep}
		}
	} else {
		parts := strings.SplitN(key, "|", 2)
		symbol, date := parts[0], parts[1]
		nn, _ := s.st.SearchNew(Filters{DateFrom: date, DateTo: date, Sort: "date_asc"}, s.viewerScope(user))
		for _, m := range nn {
			if m.Symbol == symbol {
				members = append(members, m)
			}
		}
		sort.SliceStable(members, func(i, j int) bool { return members[i].Time < members[j].Time })
	}
	for i := range members {
		members[i].Label = tabLabel(members[i])
	}
	return members
}

// orderAndDefault sorts members and picks the default page (the type marked "汇总") according to the type config (which admins can edit).
// Fallback when unconfigured: detect summary by keyword → otherwise the last item. Tab labels can be renamed via config.
// defaultTypeOrd: the built-in default tab order for unconfigured types (conclusion first, the rest following the analysis flow).
// Dragging in "Type Management" writes to type_config.ord, which takes precedence over this.
var defaultTypeOrd = map[string]int{
	"投资决策建议": 0, "综合深度研究": 0,
	"事件监测": 10, "投资机会": 10, "研报分析": 10,
	"舆情分析": 20, "重组基本面分析": 20,
	"行业分析": 30, "重组分析": 30,
	"财务分析": 40, "资本运作分析": 40,
	"估值分析":   50,
	"股权分析":   60,
	"管理能力分析": 70,
	"调研纪要":   80,
}

// defaultSeedTypes is the set of report types pre-registered on a fresh DB so the
// Type Management page ships with our real categories instead of being empty.
// Admins can rename/reassign category/reorder/add in the UI afterward.
//
// These are the actual categories our Dify workflow modules emit (dept-1 single-
// stock analysis → 投资决策/深度研究; the 3-x 重组 series → 重组决策; DeepResearch →
// 深度研究), cross-checked against the categories present in ingested data.
var defaultSeedTypes = []struct {
	Name    string
	Kind    string
	Ord     int
	Summary bool
}{
	// 投资决策 (dept-1 single-stock analysis; 投资决策建议 is the decision summary).
	// 舆情分析 (dept-1 1-2) and 管理能力分析 (dept-1 1-5) are investment inputs, not 重组/深度研究.
	{"汇总", "投资决策", 0, true},
	{"投资决策建议", "投资决策", 10, true},
	{"研报分析", "投资决策", 20, false},
	{"行业分析", "投资决策", 30, false},
	{"舆情分析", "投资决策", 35, false},
	{"估值分析", "投资决策", 40, false},
	{"财务分析", "投资决策", 50, false},
	{"股权分析", "投资决策", 60, false},
	{"管理能力分析", "投资决策", 65, false},
	{"投资机会", "投资决策", 70, false},
	// 深度研究 (DeepResearch-DS emits 综合深度研究 / 重组深度研究 for single-stock queries,
	// and 专题研究 for non-single-stock queries — macro/industry/strategy/M&A/multi-company
	// comparison, identified by title instead of a stock symbol; 调研纪要 is manual)
	{"综合深度研究", "深度研究", 0, true},
	{"重组深度研究", "深度研究", 10, false},
	{"专题研究", "深度研究", 15, false},
	{"调研纪要", "深度研究", 20, false},
	// 重组决策 (the 3-x 重组 series; 综合决策 is the 3-5 summary; the rest are its sub-models)
	{"综合决策", "重组决策", 0, true},
	{"重组基本面分析", "重组决策", 10, false},
	{"交易分析", "重组决策", 20, false},
	{"重组舆情分析", "重组决策", 30, false},
	{"资本运作分析", "重组决策", 40, false},
	{"事件监测", "重组决策", 50, false},
	{"信号监测", "重组决策", 60, false},
	// 技术分析 (Daily_Quote 缠论 / 技术分析)
	{"技术分析", "技术分析", 0, false},
	{"缠论分析", "技术分析", 10, false},
	// 每日金股 (daily event-driven picks — one card per market segment: 盘前/盘中/盘后)
	{"盘前", "每日金股", 0, true},
	{"盘中", "每日金股", 10, false},
	{"盘后", "每日金股", 20, false},
	// 未分类 (uncategorized / thematic — its own bucket)
	{"未分类", "未分类", 0, false},
}

// seedDefaultTypes registers the default report types (first run only) and returns the count.
func seedDefaultTypes(st *Store) int {
	for _, t := range defaultSeedTypes {
		st.UpsertTypeConfig(t.Name, t.Kind, "", t.Ord, t.Summary)
	}
	return len(defaultSeedTypes)
}

// defaultKindColors is the shipped kind→antd-Tag-color mapping (first run only),
// matching the pipeline kinds in kindOrder. Admins can change any of these
// afterward on the Types Management page.
var defaultKindColors = []struct {
	Kind  string
	Color string
}{
	{"重组决策", "volcano"},
	{"投资决策", "green"},
	{"深度研究", "geekblue"},
	{"技术分析", "purple"},
	{"每日金股", "cyan"},
	{"事件监测", "gold"},
}

// seedDefaultKindColors registers the default kind colors (first run only) and returns the count.
func seedDefaultKindColors(st *Store) int {
	for _, c := range defaultKindColors {
		st.SetKindColor(c.Kind, c.Color)
	}
	return len(defaultKindColors)
}

func (s *Server) orderAndDefault(members []Rep) ([]Rep, int64) {
	return s.orderAndDefaultWith(members, s.st.TypeConfigs(), s.st.Versions)
}

// orderAndDefaultWith is orderAndDefault over a type registry the caller already read, and a
// version-registry reader it calls only when the members need version labels.
func (s *Server) orderAndDefaultWith(members []Rep, cfg map[string]TypeConfig, versions func() []ReportVersion) ([]Rep, int64) {
	ord := func(r Rep) int {
		if c, ok := cfg[r.RType]; ok {
			return c.Ord
		}
		if o, ok := defaultTypeOrd[r.RType]; ok {
			return o
		}
		return 1000
	}
	sum := func(r Rep) bool {
		if c, ok := cfg[r.RType]; ok && c.IsSummary {
			return true
		}
		return isSummary(r)
	}
	out := make([]Rep, len(members))
	copy(out, members)
	for i := range out {
		if c, ok := cfg[out[i].RType]; ok && c.Label != "" {
			out[i].Label = typeTabLabel(c.Label, out[i])
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if si, sj := sum(out[i]), sum(out[j]); si != sj {
			return si // summary / comprehensive / decision come first
		}
		if oi, oj := ord(out[i]), ord(out[j]); oi != oj {
			return oi < oj
		}
		return out[i].Time < out[j].Time
	})
	// Two tabs can share a label for two different reasons, and they need different answers.
	//
	// Several DIFFERENT reports of one type — title is part of a report's identity, so one
	// code+date+subtype legitimately carries more than one — are told apart by a number, as they
	// always have been.
	//
	// Two WRITTEN FORMS of one analysis (ADR 0024) are told apart by naming the form. A number says
	// nothing about which one a reader is looking at, and until v0.4.42 that barely mattered because
	// no workflow sent a version: the case was rare. A single hand-written correction (ADR 0026) now
	// produces it every time, so a corrected report showed up as "深度分析 2" with no way to tell it
	// from the workflow's own.
	//
	// The default version keeps the bare label, so a portal that has never used versions reads
	// exactly as before.
	versioned := map[string]map[string]bool{} // label -> the set of versions carrying it
	for i := range out {
		v := out[i].Version
		if v == "" {
			v = defaultVersionName
		}
		if versioned[out[i].Label] == nil {
			versioned[out[i].Label] = map[string]bool{}
		}
		versioned[out[i].Label][v] = true
	}
	verLabel := map[string]string{}
	for _, v := range versions() {
		verLabel[v.Name] = firstNonEmpty(v.Label, v.Name)
	}
	// The number counts DISTINCT REPORTS sharing a label, not rows, so every written form of one
	// report carries the same number: "重组交易分析 2" and "重组交易分析 2 · 人工" are the two forms of the
	// same thing, and the number is what says which thing.
	//
	// Reports are told apart by title here, because that is what makes them different reports. A
	// hand-written form that has since been retitled therefore gets a number of its own — the portal
	// genuinely cannot know which report it was written from once the title stops matching, and
	// guessing would put a reader on the wrong document. The form suffix still names it.
	num := map[string]int{}
	next := map[string]int{}
	for i := range out {
		v := out[i].Version
		if v == "" {
			v = defaultVersionName
		}
		base := out[i].Label
		key := base + "\x00" + out[i].Title
		if _, ok := num[key]; !ok {
			next[base]++
			num[key] = next[base]
		}
		if n := num[key]; n > 1 {
			out[i].Label = out[i].Label + " " + strconv.Itoa(n)
		}
		if len(versioned[base]) > 1 && v != defaultVersionName {
			out[i].Label = out[i].Label + " · " + firstNonEmpty(verLabel[v], v)
		}
	}
	var def int64
	bestOrd := 1 << 30
	for _, m := range out {
		if c, ok := cfg[m.RType]; ok && c.IsSummary && c.Ord < bestOrd {
			bestOrd, def = c.Ord, m.ID
		}
	}
	if def == 0 {
		for _, m := range out {
			if isSummary(m) {
				def = m.ID
				break
			}
		}
	}
	if def == 0 && len(out) > 0 {
		def = out[len(out)-1].ID
	}
	return out, def
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func containsStr(ss []string, x string) bool {
	for _, s := range ss {
		if s == x {
			return true
		}
	}
	return false
}

// repKind returns a report's top-level category: new reports use the Kind field, otherwise it is inferred from the type.
func repKind(r Rep) string {
	if r.Kind != "" {
		return foldKind(r.Kind)
	}
	return runKind([]string{r.RType})
}

// tokenOK validates the Bearer token in the request; need = the required scope (ingest|query), and a token with scope=all passes everything.
// Besides persistent api_tokens it also accepts an ephemeral, scoped app-bridge
// token (ADR 0003) — these are query-only, so ingest paths still fall through to
// the DB check and reject them.
func (s *Server) tokenOK(r *http.Request, need string) bool {
	got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if s.appTok != nil && s.appTok.valid(got, need, time.Now()) {
		// A token minted for a user opening an app is only as good as that user's access to the app
		// right now (ADR 0048): a closed app, or a user moved into a closed OU, is cut off here, not
		// when the token's lifetime ends.
		if entry, ok := s.appTok.entry(got); ok && entry.appID != "" && entry.username != "" && s.st.appClosedFor(entry.username, entry.appID) {
			return false
		}
		return true
	}
	return s.st.TokenValid(got, need)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

// writeJSONStatus is writeJSON at a chosen status. For a refusal that has to carry more than a
// reason — jsonErrorCode's {error, code} shape covers almost all of them, but a conflict whose
// answer is "here is the row you collided with" needs the row's id too, and an id squeezed into a
// message is not something a caller can act on.
func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeJSONIfChanged answers a polled endpoint with 304 when the body is byte-identical to what
// this caller already has.
//
// It is for the console's pollers, which ask every few seconds for something that changes far less
// often than they ask. A queue with nothing happening in it is the normal case, and answering that
// case with an empty 304 costs the network nothing and — because the client keeps the object it
// already had — costs React nothing either: no parse, no setState, no re-render.
//
// The tag is a hash of the body we were going to send. That does not save the server the work of
// producing it, which would need a cheap version stamp the queue does not have; what it saves is
// everything after that, which is where the cost was. Correct by construction: if the bytes are the
// same the answer is the same.
//
// Note that /api/ is Cache-Control: no-store, so no cache along the way keeps this — the CLIENT
// holds the tag and sends it back deliberately (see lib/conditionalGet.ts). That is the point: the
// revalidation is between this handler and that poller, not something a proxy may join in on.
func writeJSONIfChanged(w http.ResponseWriter, r *http.Request, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeJSON(w, v)
		return
	}
	sum := sha256.Sum256(body)
	tag := `W/"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", tag)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if match := r.Header.Get("If-None-Match"); match != "" && match == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Write(body)
}

// apiSymbols lists stocks that have reports / autocomplete. GET /api/symbols?q=300&limit=50
func (s *Server) apiSymbols(w http.ResponseWriter, r *http.Request) {
	if !s.canQuery(r) { // Bearer(query) or a logged-in browser session
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Gated only when a session is what the caller used: this route also serves the machine surface,
	// and a Dify query token is not a reader to be held at an enrolment wall.
	if u := s.currentActiveUser(r); u != "" && !s.gateEnrolment(w, r, u) {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	// A browser session is owner-scoped to the viewer; a machine Bearer(query) caller has no session
	// so currentActiveUser is "" → viewerScope nil → unscoped (internal machine surface).
	user := s.currentActiveUser(r)
	list := s.st.ListSymbols(strings.TrimSpace(q.Get("q")), limit, s.viewerScope(user))
	out := make([]map[string]any, 0, len(list))
	for _, si := range list {
		name := si.Name // name from the DB (stocks); fall back to the in-memory map if absent
		if name == "" {
			name = s.names.Get(si.Symbol)
		}
		out = append(out, map[string]any{"symbol": si.Symbol, "name": name, "count": si.Count, "latest": si.Latest})
	}
	resp := map[string]any{"count": len(out), "symbols": out}
	// A person's suggestions show what their home cards show; a machine caller gets the list alone.
	if user != "" {
		s.attachSymbolCards(r, user, out, resp)
	}
	writeJSON(w, resp)
}

func repInList(reps []Rep, id int64) bool {
	for _, r := range reps {
		if r.ID == id {
			return true
		}
	}
	return false
}

// loadRep fetches one report for a person by id, SCOPED to what they may read — an out-of-scope id
// returns nil and the callers' nil→404 then fails closed — and records the read.
//
// Every path that serves ONE body to a human goes through here: the stock page, the run page, the
// day export, the Markdown and PDF exports, and the version switcher. Recording at this one point
// rather than in each of them is what makes the answer to "who read this report" complete, and
// keeps a path added later from silently escaping the log.
//
// The comparison view is the one path that does not, because it reads a PAIR and needs both bodies
// before it can answer at all; it scopes them itself and records through recordReportRead, which is
// the same writer. Anything that serves a body must call one of the two.
func (s *Server) loadRep(r *http.Request, user string, id int64) *Rep {
	if id <= 0 {
		return nil
	}
	rep, _ := s.st.GetNew(id, s.viewerScope(user))
	if rep != nil {
		s.recordReportRead(r, user, rep)
	}
	return rep
}

// recordReportReadAs is recordReportRead for a caller that already knows the reader's OU.
func (s *Server) recordReportReadAs(r *http.Request, user string, ou int64, rep *Rep) {
	s.st.WriteReportReadAudit(AuditEntry{
		Actor: user, ActorOU: ou, Action: AuditReportRead,
		TargetType: "report", TargetID: strconv.FormatInt(rep.ID, 10),
		Detail: auditJSON(map[string]any{"symbol": rep.Symbol, "date": rep.Date, "title": rep.Title}),
		IP:     s.auditIP(r),
	})
}

// recordReportRead logs that `user` was served this report's body.
//
// Only successful reads. A refusal is a different question — someone probing versus someone
// following a stale link — and logging those would fill the table from any 404.
// The request is carried this far for one field: a read is the action most likely to be the
// subject of "who saw this, and from where", and it was the only one recorded without an address.
func (s *Server) recordReportRead(r *http.Request, user string, rep *Rep) {
	if rep == nil {
		return
	}
	s.recordReportReadAs(r, user, s.st.PrimaryGroupOf(user), rep)
}

// ---------- Export ----------

func (s *Server) reportMD(w http.ResponseWriter, r *http.Request, user string) {
	rep := s.loadRep(r, user, pathID(r, "id"))
	if rep == nil {
		http.Error(w, "报告不存在", 404)
		return
	}
	fn := safeFile(s.repDisplayTitle(rep), strconv.FormatInt(rep.ID, 10)) + ".md"
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.QueryEscape(fn))
	w.Write([]byte(rep.MD))
}

// renderPDFHTML executes the PDF template for rep, deriving HTML from MD (htmlOf) when
// the HTML column wasn't persisted — md-only reports don't store a redundant copy.
func (s *Server) renderPDFHTML(rep *Rep, user string) (string, error) {
	data := *rep
	data.Title = s.repDisplayTitle(rep) // fold the company name into the <h1>
	if data.MD != "" {
		data.HTML = s.renderPDFMarkdown(user, data.MD)
	} else {
		data.HTML = sanitizePDFBody(htmlOf(data))
	}
	var buf strings.Builder
	if err := s.pdf.ExecuteTemplate(&buf, "pdf.html", data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (s *Server) reportPDF(w http.ResponseWriter, r *http.Request, user string) {
	rep := s.loadRep(r, user, pathID(r, "id"))
	if rep == nil {
		http.Error(w, "报告不存在", 404)
		return
	}
	renderedHTML, err := s.renderPDFHTML(rep, user)
	if err != nil {
		http.Error(w, "render", 500)
		return
	}
	pdf, err := htmlToPDFContext(r.Context(), renderedHTML)
	if err == ErrNoWkhtmltopdf {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(503)
		fmt.Fprint(w, `<div style="font-family:sans-serif;max-width:520px;margin:12vh auto;text-align:center;color:#334">`+
			`<h2 style="color:#0c447c">PDF 暂不可用</h2>`+
			`<p>本机未安装 <code>wkhtmltopdf</code>，无法在本地生成 PDF。</p>`+
			`<p><b>Docker 部署已内置</b>。Homebrew 已不再提供 wkhtmltopdf，本机可改用 Docker 部署。</p>`+
			`<p>也可先用 <b>⬇ MD</b> 导出。</p>`+
			`<p><a href="#" onclick="window.close();return false;">关闭此页</a> · <a href="/">返回首页</a></p></div>`)
		return
	}
	if err != nil {
		http.Error(w, "PDF 生成失败: "+err.Error(), 500)
		return
	}
	fn := safeFile(s.repDisplayTitle(rep), strconv.FormatInt(rep.ID, 10)) + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.QueryEscape(fn))
	w.Write(pdf)
}

func safeFile(title, fallback string) string {
	if strings.TrimSpace(title) == "" {
		return fallback
	}
	return title
}

// ---------- Entry-button management ----------

// ---------- Report-type management ----------

var kindOrder = []string{"重组决策", "投资决策", "深度研究", "技术分析", "每日金股", "未分类"}

// ---------- Account management ----------

// ---------- System settings ----------
// Old-portal credentials are stored in the DB and set via System Settings. Nothing
// reads them anymore: the live read-through and the one-shot importer that used them
// are both gone, and the old portal's reports already live in the reports table. The
// settings survive only so an admin can still see what was configured.

func uniqSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range in {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}
