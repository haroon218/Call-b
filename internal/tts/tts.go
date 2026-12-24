// Package tts turns text into audio that Asterisk can play, with a cache on disk.
package tts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Engine struct {
	Dir     string // sounds directory shared with Asterisk
	Command string // template: {lang} and {out}; text arrives on stdin
	mu      sync.Mutex
	busy    map[string]chan struct{}
}

var langRe = regexp.MustCompile(`^[a-z]{2,3}([-_][A-Za-z0-9]{2,8})*$`)

func New(dir, command string) *Engine {
	return &Engine{Dir: dir, Command: command, busy: map[string]chan struct{}{}}
}

// Say returns the path (without extension) of the spoken text.
func (e *Engine) Say(ctx context.Context, company int64, lang, text string) (string, error) {
	text = strings.TrimSpace(text)
	if lang == "" {
		lang = "en"
	}
	if !langRe.MatchString(lang) {
		return "", errors.New("unknown language " + lang)
	}
	if text == "" || len(text) > 3000 {
		return "", errors.New("the text is empty or too long")
	}
	h := sha256.Sum256([]byte(e.Command + "\x00" + lang + "\x00" + text))
	base := filepath.Join(e.Dir, fmt.Sprintf("c%d", company), "tts", hex.EncodeToString(h[:16]))
	for {
		if _, err := os.Stat(base + ".wav"); err == nil {
			return base, nil
		}
		e.mu.Lock()
		wait, running := e.busy[base]
		if !running {
			done := make(chan struct{})
			e.busy[base] = done
			e.mu.Unlock()
			err := e.render(ctx, base, lang, text)
			e.mu.Lock()
			delete(e.busy, base)
			e.mu.Unlock()
			close(done)
			return base, err
		}
		e.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func (e *Engine) render(ctx context.Context, base, lang, text string) error {
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	raw := base + ".src.wav"
	defer os.Remove(raw)
	args := strings.Fields(e.Command)
	for i := range args {
		args[i] = strings.NewReplacer("{lang}", lang, "{out}", raw).Replace(args[i])
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdin = strings.NewReader(text)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("speech: %w: %s", err, out)
	}
	return Convert(ctx, raw, base+".wav")
}

// Convert makes an 8 kHz mono WAV, the format every Asterisk can play.
func Convert(ctx context.Context, in, out string) error {
	tmp := out + ".part.wav"
	defer os.Remove(tmp)
	b, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-y", "-protocol_whitelist", "file", "-i", in, "-t", "900", "-ar", "8000", "-ac", "1", "-c:a", "pcm_s16le", "-map_metadata", "-1", tmp).CombinedOutput()
	if err != nil {
		return fmt.Errorf("convert: %w: %s", err, b)
	}
	return os.Rename(tmp, out)
}

// Seconds is the length of a WAV made by Convert.
func Seconds(path string) float64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseFloat(fmt.Sprintf("%.2f", float64(st.Size()-44)/16000), 64)
	return max(v, 0)
}
