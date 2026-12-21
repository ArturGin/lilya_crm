// Command lilya is the practice-library server and admin CLI.
//
//	lilya serve                       run migrations, the HTTP API and the background worker
//	lilya migrate                     apply database migrations and exit
//	lilya create-user -email E [-admin] [-name N]   create a user (password from LILYA_PASSWORD or prompt)
//	lilya set-password -email E       reset a user's password and sign them out everywhere
//	lilya set-role -email E -role admin|member
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/lilya/practice/internal/analysis"
	"github.com/lilya/practice/internal/auth"
	"github.com/lilya/practice/internal/config"
	"github.com/lilya/practice/internal/db"
	"github.com/lilya/practice/internal/httpapi"
	"github.com/lilya/practice/internal/integrations/bunny"
	"github.com/lilya/practice/internal/integrations/fake"
	"github.com/lilya/practice/internal/integrations/openrouter"
	"github.com/lilya/practice/internal/integrations/whisperapi"
	"github.com/lilya/practice/internal/media"
	"github.com/lilya/practice/internal/pipeline"
	"github.com/lilya/practice/internal/storage"
	"github.com/lilya/practice/internal/store"
	"github.com/lilya/practice/internal/telegram"
	"github.com/lilya/practice/internal/worker"
	"github.com/lilya/practice/web"
)

// version is the git commit the binary was built from (set by the Docker build).
var version = "dev"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(ctx, log)
	case "migrate":
		err = withStore(ctx, log, func(*store.Store) error { return nil })
	case "create-user":
		err = createUser(ctx, log, os.Args[2:])
	case "set-password":
		err = setPassword(ctx, log, os.Args[2:])
	case "set-role":
		err = setRole(ctx, log, os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: lilya <command>
  serve                                         run the server
  migrate                                       apply database migrations
  create-user -email E [-name N] [-admin]       create a user (password from $LILYA_PASSWORD or prompt)
  set-password -email E                         reset a password (signs the user out everywhere)
  set-role -email E -role admin|member          change a user's role`)
}

func withStore(ctx context.Context, log *slog.Logger, fn func(*store.Store) error) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, log); err != nil {
		return err
	}
	return fn(store.New(pool))
}

func serve(ctx context.Context, log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, log); err != nil {
		return err
	}
	st := store.New(pool)

	local, err := storage.NewLocal(cfg.DataDir)
	if err != nil {
		return err
	}

	runner, err := buildAnalysis(cfg, log)
	if err != nil {
		return err
	}
	w := worker.New(st, log.With("component", "worker"), cfg.WorkerConcurrency)
	pl := &pipeline.Pipeline{
		Store:    st,
		Storage:  local,
		FFmpeg:   media.FFmpeg{FFmpegPath: cfg.FFmpegPath, FFprobePath: cfg.FFprobePath},
		Analysis: runner,
		Worker:   w,
		Log:      log.With("component", "pipeline"),
		TempDir:  local.TempDir(),
		Lang:     cfg.AnalysisLanguage,
	}
	switch cfg.VideoHost {
	case "bunny":
		pl.Video = &bunny.Client{LibraryID: cfg.BunnyLibraryID, APIKey: cfg.BunnyAPIKey,
			CDNHost: cfg.BunnyCDNHost, TokenKey: cfg.BunnyTokenKey}
		log.Info("video host: Bunny Stream", "library", cfg.BunnyLibraryID, "cdn", cfg.BunnyCDNHost,
			"signed_urls", cfg.BunnyTokenKey != "")
		if cfg.BunnyTokenKey == "" {
			log.Warn("BUNNY_TOKEN_KEY is not set: video URLs are unsigned and can be shared")
		}
	default:
		log.Info("video host: local (videos are stored and streamed by this server)")
	}
	pl.Register()

	var bot *telegram.Bot
	if cfg.TelegramBotToken != "" {
		bot = &telegram.Bot{
			Client:        &telegram.Client{BaseURL: cfg.TelegramAPIURL, Token: cfg.TelegramBotToken},
			Store:         st,
			Pipeline:      pl,
			Log:           log.With("component", "telegram"),
			PublicURL:     cfg.PublicURL,
			Lang:          cfg.AnalysisLanguage,
			MaxVideoBytes: cfg.MaxVideoBytes,
		}
		pl.Notify = bot
	} else {
		log.Info("telegram bot disabled (set TELEGRAM_BOT_TOKEN)")
	}

	api := &httpapi.Server{Cfg: cfg, Store: st, Storage: local, Pipeline: pl, Log: log, WebFS: web.FS()}
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No Read/WriteTimeout: large uploads and long video streams are legitimate.
		MaxHeaderBytes: 64 << 10,
	}

	workerCtx, stopWorker := context.WithCancel(context.Background())
	workerDone := make(chan struct{})
	go func() {
		w.Run(workerCtx)
		close(workerDone)
	}()
	botDone := make(chan struct{})
	go func() {
		defer close(botDone)
		if bot != nil {
			bot.Run(workerCtx)
		}
	}()

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.ListenAddr, "public_url", cfg.PublicURL, "version", version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil {
			stopWorker()
			return err
		}
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	stopWorker()
	<-workerDone
	<-botDone
	return nil
}

// buildAnalysis registers the available analysis steps, in execution order.
// This is the only place where integrations are chosen and wired to the
// business logic; to plug in a new tool or model, implement analysis.Step
// (or analysis.Transcriber / analysis.LLM) and add it here.
func buildAnalysis(cfg config.Config, log *slog.Logger) (*analysis.Runner, error) {
	or := &openrouter.Client{APIKey: cfg.OpenRouterAPIKey, AppURL: cfg.PublicURL, AppTitle: "Lilya practice library"}

	var steps []analysis.Step
	var tr analysis.Transcriber
	switch cfg.TranscribeProvider {
	case "openrouter":
		tr = &openrouter.Transcriber{Client: or, ModelName: orDefault(cfg.TranscribeModel, openrouter.DefaultTranscribeModel),
			Prompt: orDefault(cfg.TranscribePrompt, analysis.WhisperPrompt(cfg.AnalysisLanguage))}
	case "whisper":
		tr = &whisperapi.Transcriber{
			ProviderName:   whisperProvider(cfg.TranscribeBaseURL),
			BaseURL:        cfg.TranscribeBaseURL,
			APIKey:         cfg.TranscribeAPIKey,
			ModelName:      orDefault(cfg.TranscribeModel, "whisper-1"),
			Prompt:         orDefault(cfg.TranscribePrompt, analysis.WhisperPrompt(cfg.AnalysisLanguage)),
			ResponseFormat: cfg.TranscribeResponseFormat,
		}
	case "fake":
		tr = fake.Transcriber{}
	}
	if tr != nil {
		steps = append(steps, &analysis.TranscribeStep{T: tr, Language: cfg.TranscribeLanguage, ChunkSeconds: cfg.TranscribeChunkSeconds})
	}
	if cfg.KeywordsEnabled {
		steps = append(steps, analysis.KeywordStep{})
	}
	var llm analysis.LLM
	switch cfg.TagProvider {
	case "openrouter":
		llm = &openrouter.LLM{Client: or, ModelName: orDefault(cfg.TagModel, openrouter.DefaultTagModel), Effort: cfg.TagEffort}
	case "fake":
		llm = fake.LLM{}
	}
	if llm != nil {
		steps = append(steps, &analysis.TagStep{
			LLM:           llm,
			Lang:          cfg.AnalysisLanguage,
			UseFrames:     config.Has(cfg.TagInputs, "frames"),
			UseTranscript: config.Has(cfg.TagInputs, "transcript"),
			MaxFrames:     cfg.TagMaxFrames,
			FrameWidth:    cfg.TagFrameWidth,
		})
	}
	runner, err := analysis.NewRunner(steps, cfg.AnalysisSteps)
	if err != nil {
		return nil, err
	}
	for _, s := range runner.Steps() {
		log.Info("analysis step available", "step", s.Name, "provider", s.Provider, "model", s.Model,
			"default", config.Has(runner.Defaults(), s.Name))
	}
	if tr == nil {
		log.Warn("speech transcription disabled (set OPENROUTER_API_KEY, or TRANSCRIBE_PROVIDER=fake for development)")
	}
	if llm == nil {
		log.Warn("AI tagging disabled (set OPENROUTER_API_KEY, or TAG_PROVIDER=fake for development)")
	}
	return runner, nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// whisperProvider labels transcripts by the Whisper endpoint they came from.
func whisperProvider(baseURL string) string {
	switch {
	case strings.Contains(baseURL, "api.openai.com"):
		return "openai"
	case strings.Contains(baseURL, "groq.com"):
		return "groq"
	default:
		return "whisper-server"
	}
}

func readPassword() (string, error) {
	if pw := os.Getenv("LILYA_PASSWORD"); pw != "" {
		return pw, nil
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "Password: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		fmt.Fprint(os.Stderr, "Repeat password: ")
		b2, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		if string(b) != string(b2) {
			return "", errors.New("passwords do not match")
		}
		return string(b), nil
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func createUser(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("create-user", flag.ExitOnError)
	email := fs.String("email", "", "email")
	name := fs.String("name", "", "display name")
	admin := fs.Bool("admin", false, "grant admin role")
	_ = fs.Parse(args)
	if *email == "" {
		return errors.New("-email is required")
	}
	pw, err := readPassword()
	if err != nil {
		return err
	}
	if err := auth.ValidatePassword(pw); err != nil {
		return err
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	role := store.RoleMember
	if *admin {
		role = store.RoleAdmin
	}
	return withStore(ctx, log, func(st *store.Store) error {
		u, err := st.CreateUser(ctx, strings.ToLower(strings.TrimSpace(*email)), *name, role, hash)
		if errors.Is(err, store.ErrConflict) {
			return errors.New("a user with this email already exists")
		}
		if err != nil {
			return err
		}
		fmt.Printf("created %s user %s (id %d)\n", u.Role, u.Email, u.ID)
		return nil
	})
}

func setPassword(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("set-password", flag.ExitOnError)
	email := fs.String("email", "", "email")
	_ = fs.Parse(args)
	pw, err := readPassword()
	if err != nil {
		return err
	}
	if err := auth.ValidatePassword(pw); err != nil {
		return err
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	return withStore(ctx, log, func(st *store.Store) error {
		u, err := st.UserByEmail(ctx, strings.ToLower(strings.TrimSpace(*email)))
		if err != nil {
			return fmt.Errorf("find user: %w", err)
		}
		if err := st.SetPassword(ctx, u.ID, hash); err != nil {
			return err
		}
		if err := st.DeleteUserSessions(ctx, u.ID, 0); err != nil {
			return err
		}
		if err := st.UnlinkUserTelegram(ctx, u.ID); err != nil {
			return err
		}
		fmt.Println("password updated; all sessions (and the Telegram bot login) revoked")
		return nil
	})
}

func setRole(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("set-role", flag.ExitOnError)
	email := fs.String("email", "", "email")
	role := fs.String("role", "", "admin or member")
	_ = fs.Parse(args)
	if *role != store.RoleAdmin && *role != store.RoleMember {
		return errors.New("-role must be admin or member")
	}
	return withStore(ctx, log, func(st *store.Store) error {
		u, err := st.UserByEmail(ctx, strings.ToLower(strings.TrimSpace(*email)))
		if err != nil {
			return fmt.Errorf("find user: %w", err)
		}
		if err := st.SetRole(ctx, u.ID, *role); err != nil {
			return err
		}
		fmt.Printf("%s is now %s\n", u.Email, *role)
		return nil
	})
}
