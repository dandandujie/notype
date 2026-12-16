package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CommandPauseDetector is ported directly from tiptour-macos/TipTour/Voice/VoiceDecision.swift.
// It uses audio recorder timestamps so a stalled UI frame cannot count as speech:
// speech >= 0.012 for >= 3 samples, followed by >= 0.55s of silence -> auto-submit.
type CommandPauseDetector struct {
	speechSamples int
	lastSpeechSec float64
	hasSpeech     bool
	sent          bool
}

func (d *CommandPauseDetector) ShouldSubmit(level float64, atSec float64) bool {
	if d.sent {
		return false
	}
	if level >= 0.012 {
		if d.hasSpeech && atSec-d.lastSpeechSec > 0.25 && d.speechSamples < 3 {
			d.speechSamples = 0
		}
		d.speechSamples++
		d.lastSpeechSec = atSec
		d.hasSpeech = true
	} else if d.hasSpeech && d.speechSamples >= 3 && atSec-d.lastSpeechSec >= 0.55 {
		d.sent = true
	}
	return d.sent
}

func (d *CommandPauseDetector) Reset() {
	d.speechSamples = 0
	d.lastSpeechSec = 0
	d.hasSpeech = false
	d.sent = false
}

// LocalWhisperClient implements Freefall's strict privacy-preserving local whisper.cpp client:
// ONLY allows literal loopback hosts (127.0.0.1 / ::1), refuses HTTP redirects,
// ignores system proxies, and sends no API key.
type LocalWhisperClient struct {
	BaseURL  string
	Language string
	Client   *http.Client
}

func DefaultLoopbackWhisperURL() string {
	return (&url.URL{
		Scheme: "http",
		Host:   "127.0.0.1:8178",
		Path:   "/v1/audio/transcriptions",
	}).String()
}

func NewLocalWhisperClient(baseURL, language string) (*LocalWhisperClient, error) {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultLoopbackWhisperURL()
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid whisper-local URL: %w", err)
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("whisper-local refuses non-loopback host %q (must be 127.0.0.1 or ::1)", host)
	}
	transport := &http.Transport{
		Proxy: nil, // Explicitly ignore HTTP_PROXY / system proxies.
	}
	client := &http.Client{
		Timeout:   15 * time.Second,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return fmt.Errorf("whisper-local refuses redirects")
		},
	}
	return &LocalWhisperClient{
		BaseURL:  baseURL,
		Language: language,
		Client:   client,
	}, nil
}

// TranscribeWAV sends WAV audio bytes to the local whisper.cpp server and returns the transcript.
func (c *LocalWhisperClient) TranscribeWAV(ctx context.Context, wavBytes []byte) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "speech.wav")
	if err != nil {
		return "", err
	}
	if _, err := part.Write(wavBytes); err != nil {
		return "", err
	}
	_ = mw.WriteField("model", "whisper-1")
	if c.Language != "" && c.Language != "auto" {
		_ = mw.WriteField("language", c.Language)
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("whisper-local HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Text), nil
}
