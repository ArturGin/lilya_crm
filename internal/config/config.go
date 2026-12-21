// Package config loads runtime configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr  string
	DatabaseURL string
	// PublicURL is the externally visible origin, e.g. https://practice.example.com.
	PublicURL string
	DataDir   string

	CookieSecure bool
	SessionTTL   time.Duration
	AllowSignup  bool
	// TrustProxy makes the server honour X-Forwarded-For / X-Real-IP. Enable
	// only when running behind a reverse proxy you control.
	TrustProxy bool

	MaxVideoBytes int64
	MaxImageBytes int64

	FFmpegPath  string
	FFprobePath string

	WorkerConcurrency int

	// Video analysis pipeline.
	// AnalysisSteps selects which configured steps run automatically, in
	// order (empty = every available step).
	AnalysisSteps    []string
	AnalysisLanguage string

	// OpenRouter (https://openrouter.ai): one key for every AI model.
	OpenRouterAPIKey string

	// Step "transcribe": speech-to-text.
	// TranscribeProvider: "openrouter" (an audio-capable LLM), "whisper"
	// (any OpenAI-compatible /audio/transcriptions endpoint), "fake" (canned
	// text, for development) or "" (step off).
	TranscribeProvider       string
	TranscribeBaseURL        string // whisper only
	TranscribeAPIKey         string // whisper only
	TranscribeModel          string
	TranscribeLanguage       string
	TranscribeResponseFormat string // whisper only
	TranscribeChunkSeconds   int
	TranscribePrompt         string

	// Step "keywords": built-in dictionary matching on the transcript.
	KeywordsEnabled bool

	// Step "tagging": a multimodal LLM writes the final analysis.
	// TagProvider: "openrouter", "fake" (deterministic tags, for
	// development) or "" (step off).
	TagProvider   string
	TagModel      string
	TagEffort     string   // reasoning effort; "" = model default
	TagInputs     []string // "transcript", "frames"
	TagMaxFrames  int
	TagFrameWidth int

	// Video hosting. VideoHost "bunny" stores, encodes and streams videos on
	// Bunny Stream; "local" keeps them on this server (development).
	VideoHost      string
	BunnyLibraryID string
	BunnyAPIKey    string
	BunnyCDNHost   string // e.g. vz-1234abcd-567.b-cdn.net
	BunnyTokenKey  string // CDN token authentication key ("" = unsigned URLs)

	// Admin Telegram bot (notifications + video uploads). Off without a token.
	TelegramBotToken string
	// TelegramAPIURL is the Bot API endpoint: the public one (20 MB download
	// limit) or a local telegram-bot-api server started with --local.
	TelegramAPIURL string
}

func Load() (Config, error) {
	c := Config{
		ListenAddr:        env("LISTEN_ADDR", ":8080"),
		DatabaseURL:       env("DATABASE_URL", ""),
		PublicURL:         strings.TrimRight(env("PUBLIC_URL", "http://localhost:8080"), "/"),
		DataDir:           env("DATA_DIR", "./data"),
		CookieSecure:      envBool("COOKIE_SECURE", true),
		SessionTTL:        envDuration("SESSION_TTL", 30*24*time.Hour),
		AllowSignup:       envBool("ALLOW_SIGNUP", false),
		TrustProxy:        envBool("TRUST_PROXY", false),
		MaxVideoBytes:     envInt64("MAX_VIDEO_MB", 4096) << 20,
		MaxImageBytes:     envInt64("MAX_IMAGE_MB", 20) << 20,
		FFmpegPath:        env("FFMPEG_PATH", "ffmpeg"),
		FFprobePath:       env("FFPROBE_PATH", "ffprobe"),
		WorkerConcurrency: int(envInt64("WORKER_CONCURRENCY", 1)),
		AnalysisSteps:     list(env("ANALYSIS_STEPS", "")),
		AnalysisLanguage:  env("ANALYSIS_LANGUAGE", "ru"),

		OpenRouterAPIKey: env("OPENROUTER_API_KEY", ""),

		TranscribeProvider:       strings.ToLower(env("TRANSCRIBE_PROVIDER", "")),
		TranscribeBaseURL:        strings.TrimRight(env("TRANSCRIBE_BASE_URL", ""), "/"),
		TranscribeAPIKey:         env("TRANSCRIBE_API_KEY", ""),
		TranscribeModel:          env("TRANSCRIBE_MODEL", ""),
		TranscribeResponseFormat: env("TRANSCRIBE_RESPONSE_FORMAT", "verbose_json"),
		TranscribeChunkSeconds:   int(envInt64("TRANSCRIBE_CHUNK_SECONDS", 1200)),
		TranscribePrompt:         env("TRANSCRIBE_PROMPT", ""),

		KeywordsEnabled: envBool("KEYWORDS_ENABLED", true),

		TagProvider:   strings.ToLower(env("TAG_PROVIDER", "")),
		TagModel:      env("TAG_MODEL", ""),
		TagEffort:     env("TAG_EFFORT", ""),
		TagInputs:     list(env("TAG_INPUTS", "transcript,frames")),
		TagMaxFrames:  int(envInt64("TAG_MAX_FRAMES", 90)),
		TagFrameWidth: int(envInt64("TAG_FRAME_WIDTH", 768)),

		VideoHost:      strings.ToLower(env("VIDEO_HOST", "")),
		BunnyLibraryID: env("BUNNY_LIBRARY_ID", ""),
		BunnyAPIKey:    env("BUNNY_API_KEY", ""),
		BunnyCDNHost:   strings.TrimSuffix(strings.TrimPrefix(env("BUNNY_CDN_HOST", ""), "https://"), "/"),
		BunnyTokenKey:  env("BUNNY_TOKEN_KEY", ""),

		TelegramBotToken: env("TELEGRAM_BOT_TOKEN", ""),
		TelegramAPIURL:   strings.TrimRight(env("TELEGRAM_API_URL", "https://api.telegram.org"), "/"),
	}
	c.TranscribeLanguage = env("TRANSCRIBE_LANGUAGE", c.AnalysisLanguage)
	if c.TranscribeLanguage == "auto" {
		c.TranscribeLanguage = ""
	}
	// Providers default to OpenRouter when its key is set; a Whisper endpoint
	// (TRANSCRIBE_BASE_URL) selects the whisper transcriber.
	if c.TranscribeProvider == "" {
		switch {
		case c.TranscribeBaseURL != "":
			c.TranscribeProvider = "whisper"
		case c.OpenRouterAPIKey != "":
			c.TranscribeProvider = "openrouter"
		}
	}
	if c.TagProvider == "" && c.OpenRouterAPIKey != "" {
		c.TagProvider = "openrouter"
	}
	if c.TranscribeProvider == "none" {
		c.TranscribeProvider = ""
	}
	if c.TagProvider == "none" {
		c.TagProvider = ""
	}

	if c.VideoHost == "" {
		c.VideoHost = "local"
		if c.BunnyLibraryID != "" {
			c.VideoHost = "bunny"
		}
	}

	if c.DatabaseURL == "" {
		return c, fmt.Errorf("DATABASE_URL is required")
	}
	if c.WorkerConcurrency < 1 {
		c.WorkerConcurrency = 1
	}
	if c.TagMaxFrames < 4 {
		c.TagMaxFrames = 4
	}
	switch c.TranscribeProvider {
	case "", "fake":
	case "openrouter":
		if c.OpenRouterAPIKey == "" {
			return c, fmt.Errorf("TRANSCRIBE_PROVIDER=openrouter needs OPENROUTER_API_KEY")
		}
	case "whisper":
		if c.TranscribeBaseURL == "" {
			return c, fmt.Errorf("TRANSCRIBE_PROVIDER=whisper needs TRANSCRIBE_BASE_URL")
		}
	default:
		return c, fmt.Errorf("TRANSCRIBE_PROVIDER must be openrouter|whisper|fake|none")
	}
	switch c.TagProvider {
	case "", "fake":
	case "openrouter":
		if c.OpenRouterAPIKey == "" {
			return c, fmt.Errorf("TAG_PROVIDER=openrouter needs OPENROUTER_API_KEY")
		}
	default:
		return c, fmt.Errorf("TAG_PROVIDER must be openrouter|fake|none")
	}
	switch c.TagEffort {
	case "", "none", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		return c, fmt.Errorf("TAG_EFFORT must be one of none|minimal|low|medium|high|xhigh|max")
	}
	for _, in := range c.TagInputs {
		if in != "transcript" && in != "frames" {
			return c, fmt.Errorf("TAG_INPUTS: unknown input %q (use transcript, frames)", in)
		}
	}
	switch c.VideoHost {
	case "local":
	case "bunny":
		if c.BunnyLibraryID == "" || c.BunnyAPIKey == "" || c.BunnyCDNHost == "" {
			return c, fmt.Errorf("VIDEO_HOST=bunny needs BUNNY_LIBRARY_ID, BUNNY_API_KEY and BUNNY_CDN_HOST")
		}
	default:
		return c, fmt.Errorf("VIDEO_HOST must be bunny or local")
	}
	if c.AnalysisLanguage != "ru" && c.AnalysisLanguage != "en" {
		return c, fmt.Errorf("ANALYSIS_LANGUAGE must be ru or en")
	}
	return c, nil
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envInt64(key string, def int64) int64 {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return n
}

func envDuration(key string, def time.Duration) time.Duration {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}

func list(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Has reports whether v is in list.
func Has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
