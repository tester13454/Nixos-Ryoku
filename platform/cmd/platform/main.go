// Command platform runs the AI character platform backend: auth, usage
// gating, coin ledger, chat persistence, and the OpenAI-compatible
// completion endpoint that an AGPL client such as SillyTavern targets.
package main

import (
	"bufio"
	"context"
	"errors"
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
	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/devices"
	"github.com/mst/charplatform/internal/gate"
	"github.com/mst/charplatform/internal/store"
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

	// --- Adapters: mock/real chosen by config (WS4) ------------------------
	ads := newAdNetwork(cfg, st)
	pay := newPayments(cfg)
	geo := newGeo(cfg)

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

	srv := api.New(cfg, st, am, g, ads, pay, geo, models, log, trainingStore, devicesStore)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           requestLogger(log, srv),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      0, // streaming responses can be long-lived
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("platform listening", "addr", cfg.Addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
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

func newGeo(cfg *config.Config) adapters.GeoPort {
	switch cfg.Geo {
	case "mock":
		return mock.NewGeo()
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
