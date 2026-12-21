// Package videohost defines the contract between the app and an external
// video host (Bunny Stream today) that stores, encodes and streams videos.
//
// STABLE CONTRACT — owner-reviewed (see AGENTS.md, .github/CODEOWNERS).
// Business code (pipeline, httpapi) uses only these types; the provider
// lives in internal/integrations/<host> and is wired up in cmd/lilya. When no
// host is configured the app falls back to local mode: ffmpeg makes the
// video web-playable and the server streams it from disk.
package videohost

import (
	"context"
	"errors"
	"time"
)

// ErrPermanent marks failures that retrying will not fix.
var ErrPermanent = errors.New("permanent video host error")

// Host is an external video host.
//
// Errors: wrap failures that retrying cannot fix (bad key, unknown video)
// with ErrPermanent; anything else is retried with the job.
type Host interface {
	// Name labels hosted assets in the database, e.g. "bunny".
	Name() string

	// Create registers a new, empty video and returns its id on the host.
	Create(ctx context.Context, title string) (id string, err error)
	// Upload sends a local file as the video's source (server-side upload).
	Upload(ctx context.Context, id, path string) error
	// DirectUpload returns what a browser needs to upload the source itself
	// (resumable TUS upload), so large files never pass through our server.
	DirectUpload(id, title, filetype string, ttl time.Duration) DirectUpload
	// Status reports encoding progress and, once ready, the video's metadata.
	Status(ctx context.Context, id string) (Status, error)
	// Delete removes the video from the host. Unknown ids are not an error.
	Delete(ctx context.Context, id string) error

	// Playback returns short-lived URLs for members to watch the video.
	Playback(id string, st Status, ttl time.Duration) Playback
	// FetchForAnalysis downloads a rendition small enough for analysis
	// (frames and audio) into the file at dst.
	FetchForAnalysis(ctx context.Context, id string, st Status, dst string) error
	// FetchThumbnail returns the host's poster image (JPEG).
	FetchThumbnail(ctx context.Context, id string, st Status) ([]byte, error)

	// Origins lists the origins the browser must be allowed to contact
	// (Content-Security-Policy) for playback and direct uploads.
	Origins() []string
}

type State string

const (
	StateProcessing State = "processing" // uploading, queued or encoding
	StateReady      State = "ready"      // fully encoded and playable
	StateFailed     State = "failed"
)

// Status of a hosted video.
type Status struct {
	State           State
	Progress        int    // encoding progress 0–100
	Error           string // set when State is failed
	DurationSeconds int
	Width, Height   int
	// Renditions are the encoded heights available, e.g. [360 720 1080].
	Renditions []int
	// Provider-specific details the integration needs later (e.g. file
	// names); business code passes Status back unchanged.
	Extra map[string]string
}

// DirectUpload tells a browser where and how to upload (TUS protocol).
type DirectUpload struct {
	Endpoint  string            `json:"endpoint"`
	Headers   map[string]string `json:"headers"`
	Metadata  map[string]string `json:"metadata"`
	ExpiresAt time.Time         `json:"expires_at"`
}

// Playback holds signed, expiring URLs.
type Playback struct {
	HLS       string    `json:"hls"`           // adaptive stream (preferred)
	MP4       string    `json:"mp4,omitempty"` // progressive fallback, if available
	Poster    string    `json:"poster,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}
