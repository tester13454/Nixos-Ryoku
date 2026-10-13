// Command platform runs the AI character platform backend: auth, usage
// gating, coin ledger, chat persistence, and the OpenAI-compatible
// completion endpoint that an AGPL client such as SillyTavern targets.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/adapters/mock"
	"github.com/mst/charplatform/internal/adapters/oai"
	"github.com/mst/charplatform/internal/adapters/ollamaback"
	"github.com/mst/charplatform/internal/api"
	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/bus"
	"github.com/mst/charplatform/internal/claimdetect"
	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/devices"
	"github.com/mst/charplatform/internal/gate"
	"github.com/mst/charplatform/internal/geoasn"
	"github.com/mst/charplatform/internal/mail"
	"github.com/mst/charplatform/internal/pooling"
	"github.com/mst/charplatform/internal/profile"
	"github.com/mst/charplatform/internal/queue"
	"github.com/mst/charplatform/internal/quarantine"
	"github.com/mst/charplatform/internal/review"
	"github.com/mst/charplatform/internal/retrieval"
	"github.com/mst/charplatform/internal/store"
	"github.com/mst/charplatform/internal/tlsfp"
	"github.com/mst/charplatform/internal/training"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: parseLevel(cfg.LogLevel)}))
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// --- Store -------------------------------------------------------------
	st, err := store.Open(ctx, cfg.DBURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	log.Info("database ready", "url", redactDSN(cfg.DBURL))

	// The ASN range table is operator-supplied and optional: a missing
	// file disables Tier-2 velocity analysis, and every consumer
	// abstains. A malformed file is fatal at startup -- silently
	// degrading to empty lookups would be worse than refusing to boot.
	var geoASN *geoasn.DB
	if cfg.GeoASNCSV != "" {
		db, err := geoasn.LoadFile(cfg.GeoASNCSV)
		if err != nil {
			return fmt.Errorf("load ASN data: %w", err)
		}
		geoASN = db
		log.Info("asn data ready")
	} else {
		// Loud by design: Tier-2 velocity is blind without range data,
		// and a silent gap reads as coverage. Convert a GeoLite2 export
		// with scripts/geolite2-to-csv.py and point PLATFORM_GEOASN_CSV
		// at the result.
		log.Warn("asn data missing: Tier-2 velocity analysis is blind; quarantine rows keep zero coordinates")
	}

	// --- Adapters: mock/real chosen by config (WS4) ------------------------
	ads := newAdNetwork(cfg, st)
	pay := newPayments(cfg)
	geo := newGeo(cfg, geoASN)

	var models adapters.ModelPort
	switch cfg.ModelBack {
	case "mock":
		models = mock.NewModel()
	case "openai", "vllm", "llamacpp":
		// A model served elsewhere: a GPU box, or a hosted uncensored provider.
		// The extended sampler is on by default because both of those accept
		// llama.cpp's parameter names, and the repetition penalty is the one
		// that keeps a roleplay turn from looping.
		models = oai.New(oai.Options{
			BaseURL:         cfg.ModelBackendURL,
			APIKey:          cfg.ModelAPIKey,
			ExtendedSampler: cfg.ModelExtendedSampler,
			ModelOverride:   cfg.ModelProviderName,
			Timeout:         cfg.ModelTimeout,
		})
	default:
		models = ollamaback.New(cfg.ModelBackendURL, cfg.ModelKeepAlive)
	}
	log.Info("adapters", "ads", cfg.AdNetwork, "payments", cfg.Payments,
		"geo", cfg.Geo, "models", cfg.ModelBack)

	// --- Domain services ---------------------------------------------------
	am := auth.NewManager(cfg.TokenSecret, cfg.TokenTTL)

	// Quiet hours (WS9) are load-based. inference-load.nix measures the device
	// and latches a verdict with hysteresis; we read that verdict rather than
	// guessing from a flag, so the detector's work actually reaches the gate.
	//
	// The configured flag remains an override: setting it forces the window
	// open, which is the manual control the plan asks for when you want quiet
	// hours regardless of what the sensors say.
	var quiet func() bool
	if cfg.QuietHoursFile != "" {
		signal := gate.NewQuietSignal(cfg.QuietHoursFile, cfg.QuietHoursMaxAge)
		quiet = func() bool {
			if cfg.QuietHoursEnable {
				return true
			}
			return signal()
		}
	} else {
		quiet = func() bool { return cfg.QuietHoursEnable }
	}

	g := gate.New(cfg, st, geo, quiet)

	// The training store (WS13) is separate and optional. A failure to open it is
	// logged and the service carries on without capture: losing the ability to
	// collect feedback is not a reason to stop serving chat, and a missing DSN is
	// the normal state of a deployment that has not opted in.
	var trainingStore *training.Store
	if cfg.TrainingDSN != "" {
		ts, err := training.Open(ctx, cfg.TrainingDSN, []byte(cfg.TrainingPepper))
		switch {
		case err != nil:
			log.Warn("training store unavailable; feedback capture off", "error", err)
		default:
			if err := ts.Migrate(ctx); err != nil {
				log.Warn("training store migrate failed; feedback capture off", "error", err)
				ts.Close()
			} else {
				trainingStore = ts
				defer ts.Close()
				log.Info("training store ready", "enabled", cfg.TrainingEnabled)
			}
		}
	}

	// The devices store (anti-abuse fingerprints) is separate and
	// fail-open, same posture as training: losing device correlation must
	// never stop serving chat, and an empty DSN is the normal state of a
	// deployment that has not provisioned it.
	var devicesStore *devices.Store
	if cfg.DevicesDSN != "" {
		ds, err := devices.Open(ctx, cfg.DevicesDSN)
		if err != nil {
			log.Warn("devices store unavailable; device correlation off", "error", err)
		} else if err := ds.Migrate(ctx); err != nil {
			log.Warn("devices store migrate failed; device correlation off", "error", err)
			ds.Close()
		} else {
			devicesStore = ds
			defer ds.Close()
			log.Info("devices store ready")
		}
	}

	// The review-copy store (human review of automated bans) is
	// separate and fail-open like devices: a missing review drawer must
	// never stop enforcement, but the loss is logged loudly because the
	// receipt is the reviewer's only starting point.
	var reviewStore *review.Store
	if cfg.ReviewDSN != "" {
		rs, err := review.Open(ctx, cfg.ReviewDSN)
		if err != nil {
			log.Warn("review store unavailable; ban review copies off", "error", err)
		} else if err := rs.Migrate(ctx); err != nil {
			log.Warn("review store migrate failed; ban review copies off", "error", err)
			rs.Close()
		} else {
			reviewStore = rs
			defer rs.Close()
			log.Info("review store ready")
		}
	}

	srv := api.New(cfg, st, am, g, ads, pay, geo, models, log, trainingStore, devicesStore)
	// Busy-hours priority turnstile: capacity 1 models the serial
	// inference backend. Priority holders skip the standard lane while
	// busy; idle hours pass straight through.
	srv.SetTurnstile(queue.New(1))
	// BYOK key encryption: distinct purpose from the token secret, but
	// derived from the same server-held material; a dedicated secret
	// can replace this without touching sessions. Absent secret
	// disables BYOK writes (routes still answer, store refuses).
	if err := st.EnsureAEAD(cfg.TokenSecret); err != nil {
		log.Warn("byok cipher unavailable; BYOK writes disabled", "error", err)
	}
	srv.SetReviewStore(reviewStore)
	srv.SetGeoASN(geoASN)

	// Message bus: Redis inspection jobs, RabbitMQ enforcement events.
	// Both halves fail open inside NewBus (unreachable brokers degrade
	// to database-only operation), so this never blocks startup.
	busConn := bus.NewBus(cfg.RedisURL, cfg.RabbitMQURL, log)
	defer busConn.Close()
	srv.SetBus(busConn)
	log.Info("message bus ready", "redis", busConn.RedisUp(), "rabbitmq", busConn.AMQPUp())

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           requestLogger(log, srv),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      0, // streaming responses can be long-lived
		IdleTimeout:       120 * time.Second,
		ConnContext:       tlsfp.ConnContextFunc,
	}

	// Weekly behavior pooling (Privacy Policy v2026.12 §36): aggregates
	// only, K>=10, no identity ever written. Analytics job — fail-open.
	go pooling.Run(ctx, st, cfg.TokenSecret, log)

	// Governed dataset builds (WS13): versioned snapshots over
	// consented training captures with lineage, moderation filtering,
	// dedupe, and language ID. Subjects only, never accounts.
	// Fail-open like pooling; a failed build only logs.
	if trainingStore != nil {
		go training.Run(ctx, trainingStore, log)
	}

	// Macro-pattern claim scoring: sweep expired telemetry, score every
	// recent claimant's 90-day cadence, flag rigid or burn-heavy accounts
	// into the enforcement pipeline. Detection job — fail-open.
	go claimdetect.Run(ctx, st, log)

	// Longitudinal profiling: per-account baselines, behavioral flags,
	// age scoring with restrict-first lifecycle, same-author relinking
	// corroboration. The classify embedder is optional: empty URL runs
	// the heuristic profiler without model-backed heads. Detection job —
	// fail-open. Same typed-nil guard as quarantine below.
	var pembed *retrieval.Embedder
	if cfg.ClassifyURL != "" {
		pembed = retrieval.NewSidecarEmbedder(cfg.ClassifyURL, cfg.RetrievalTimeout)
	}
	var pdev profile.Devices
	if devicesStore != nil {
		pdev = devicesStore
	}
	peng := profile.New(st, pdev, pembed, log)
	// Shadow age classifier (log-only): unreachable service degrades
	// to heuristic-only profiling. Wire after New like the embedder.
	if cfg.AgeClassURL != "" {
		peng.SetShadow(retrieval.NewAgeClassifier(cfg.AgeClassURL, cfg.RetrievalTimeout))
		if cfg.AgeModelEnforce {
			// Released from shadow per Privacy v2026.12 §44: published
			// before enabling. High-confidence verdicts hold; mid band
			// flags; rest log-only.
			peng.SetAgeModelEnforce(true)
			log.Info("age classifier ENFORCING (v2026.12 §44)", "url", cfg.AgeClassURL)
		} else {
			log.Info("age shadow classifier configured (log-only)", "url", cfg.AgeClassURL)
		}
	}
	// Hold lifecycle callbacks into the API layer: the review copy
	// needs the review store + device hashes, and the SLA clock needs
	// the suspension hammer -- both live on the Server, not here.
	peng.OnHoldPlaced = srv.RecordAgeHoldReview
	peng.Ban = srv.HoldBanFunc()
	peng.SLA = time.Duration(cfg.AgeHoldSLAHours) * time.Hour
	go peng.Run(ctx)

	// Device-quarantine inspection: sweep pending secondary-device logins,
	// run the three inspection tiers, release clean transfers and flag
	// handoffs into the wave pipeline. Detection job — fail-open. The
	// typed-nil guard matters: a nil *devices.Store wrapped in the
	// interface would read non-nil and panic on first use.
	var qdev quarantine.Devices
	if devicesStore != nil {
		qdev = devicesStore
	}
	qeng := quarantine.New(st, qdev, log)
	qeng.SetBus(busConn)
	go qeng.Run(ctx)

	// Enforcement audit tail: every hold, release, wave, and verdict
	// streams to the log for operators. Notify-only; the database
	// receipts are the record. No-op without RabbitMQ.
	go func() {
		if err := busConn.ConsumeAudit(ctx, log); err != nil && err != bus.ErrDisabled {
			log.Warn("audit tail ended", "error", err)
		}
	}()

	// Mail delivery: verification links and appeal-outcome notices drain
	// from the outbox on a short timer. Fail-open like every other
	// worker; an unconfigured relay idles instead of erroring.
	go mail.New(st, mail.Config{
		Host: cfg.SMTPHost, Port: cfg.SMTPPort,
		Username: cfg.SMTPUser, Password: cfg.SMTPPass, From: cfg.SMTPFrom,
	}, log).Run(ctx)

	// Memory subscription sweeper: renew covered overage windows,
	// start grace + billing prompts on shortfall, trim past-grace
	// accounts to quota. Hourly like enforcement; per-account errors
	// skip, never abort. Fail-open: billing must never take down chat.
	go func() {
		run := func() {
			renewed, graced, trimmed, freed, err := st.SweepMemorySubs(ctx,
				cfg.MemoryQuotaBytes, cfg.MemoryOverageBlock, cfg.MemoryOveragePrice,
				72*time.Hour)
			if err != nil {
				log.Warn("memory sweep failed", "error", err)
				return
			}
			if renewed+graced+trimmed > 0 {
				log.Info("memory sweep", "renewed", renewed, "graced", graced,
					"trimmed", trimmed, "freed_bytes", freed)
			}
		}
		run()
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				run()
			}
		}
	}()

	// Enforcement v2 waves: score flags → grow case rosters → execute
	// due waves. Runs at startup and hourly (waves fire on their own
	// schedule; more frequent passes just mean faster late-joiner pickup).
	// Fail-open: enforcement must never take the service down.
	if srv.Enforcement() != nil {
		eng := srv.Enforcement()
		go func() {
			run := func() {
				if err := eng.RunScorePass(ctx); err != nil {
					log.Warn("enforcement score pass failed", "err", err)
				}
				if _, err := eng.RunWavePass(ctx); err != nil {
					log.Warn("enforcement wave pass failed", "err", err)
				}
			}
			run()
			t := time.NewTicker(time.Hour)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					run()
				}
			}
		}()
	}

	// The listener peeks every connection for a TLS ClientHello (JA3/JA4
	// for the quarantine worker) and optionally terminates TLS itself.
	// Plaintext loopback behaves exactly as before; see tlsfp.
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	var tlsCfg *tls.Config
	if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			return fmt.Errorf("load TLS certificate: %w", err)
		}
		tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		log.Info("platform terminating TLS", "addr", cfg.Addr)
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("platform listening", "addr", cfg.Addr)
		if err := httpSrv.Serve(tlsfp.Listener(ln, 2*time.Second, tlsCfg)); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
		shutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return httpSrv.Shutdown(shutCtx)
	}
}

func newAdNetwork(cfg *config.Config, st *store.Store) adapters.AdPort {
	switch cfg.AdNetwork {
	case "mock":
		return mock.NewAds(cfg.CoinPerAdBase)
	default:
		// Real networks are not wired yet; fall back to mock so development
		// never silently talks to a live ad account.
		slog.Warn("ad adapter not implemented, using mock", "requested", cfg.AdNetwork)
		return mock.NewAds(cfg.CoinPerAdBase)
	}
}

func newPayments(cfg *config.Config) adapters.PaymentPort {
	switch cfg.Payments {
	case "mock":
		return mock.NewPayments()
	default:
		slog.Warn("payment adapter not implemented, using mock", "requested", cfg.Payments)
		return mock.NewPayments()
	}
}

func newGeo(cfg *config.Config, asnDB *geoasn.DB) adapters.GeoPort {
	switch cfg.Geo {
	case "mock":
		return mock.NewGeo()
	case "geoasn":
		// Real tiering over the operator CSV. Absent/unmapped IPs
		// fail open to tier B (never A), so a stale table cannot
		// silently re-price traffic upward.
		g := geoasn.NewGeo(asnDB)
		if asnDB == nil {
			slog.Warn("geo=geoasn but no ASN CSV loaded; every lookup fails open to tier B (convert GeoLite2 with scripts/geolite2-to-csv.py)")
		}
		return g
	default:
		slog.Warn("geo adapter not implemented, using mock", "requested", cfg.Geo)
		return mock.NewGeo()
	}
}

// requestLogger logs method/path/status without touching bodies (privacy).
func requestLogger(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Debug("request", "method", r.Method, "path", r.URL.Path,
			"status", rec.status, "dur_ms", time.Since(start).Milliseconds())
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Flush keeps SSE working through the logging wrapper.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack keeps WebSocket upgrades working through the logging wrapper. The
// status is whatever was last written before the upgrade, which is all the
// access log can honestly say about a hijacked connection.
func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := r.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("underlying writer does not support hijacking")
}

// Unwrap exposes the wrapped writer so libraries that probe for optional
// interfaces (http.Hijacker via Unwrap chains) keep working.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func parseLevel(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// redactDSN strips credentials from a Postgres URL before logging it.
func redactDSN(dsn string) string {
	// Avoids logging passwords embedded in the DSN.
	out := make([]rune, 0, len(dsn))
	for i, r := range dsn {
		if i == 0 {
			out = append(out, r)
			continue
		}
		if r == '@' {
			// Keep only the part after '@' (host/db) and drop userinfo.
			idx := 0
			for idx < len(dsn) {
				if dsn[idx] == '@' {
					break
				}
				idx++
			}
			out = append(out, []rune("***")...)
			out = append(out, []rune(dsn[idx+1:])...)
			break
		}
		out = append(out, r)
	}
	return string(out)
}
