package api

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// sentences cuts a text that arrives in pieces into parts that can be spoken one after the other. The first part comes early, so the caller does not wait.
type sentences struct {
	buf string
	n   int
}

var (
	marks    = regexp.MustCompile(`(?s)\[\[.*?\]\]|<think>.*?</think>`)
	links    = regexp.MustCompile(`(https?://|www\.)\S+`)
	bullets  = regexp.MustCompile(`(?m)^\s*([-•*]|#+)\s+`)
	shortcut = regexp.MustCompile(`(?i)(^|[\s(])(mr|mrs|ms|dr|st|no|nr|rs|approx|e\.g|i\.e|z\.b|vs|[a-z])\.$`)
)

// sayable takes away what is only for the eyes.
func sayable(t string) string {
	t = links.ReplaceAllString(marks.ReplaceAllString(t, ""), "")
	t = bullets.ReplaceAllString(forEyes.ReplaceAllString(t, ""), "")
	return strings.Join(strings.Fields(t), " ")
}

func (s *sentences) add(t string) []string {
	s.buf += t
	out := []string{}
	for {
		// A mark that is not closed yet waits for its end.
		s.buf = marks.ReplaceAllString(s.buf, "")
		free := s.buf
		for _, m := range []string{"[[", "<think>"} {
			if i := strings.Index(free, m); i >= 0 {
				free = free[:i]
			}
		}
		i := cutAt(free, s.n == 0)
		if i < 0 {
			return out
		}
		out = s.push(out, s.buf[:i])
		s.buf = s.buf[i:]
	}
}

func (s *sentences) push(out []string, t string) []string {
	if t = sayable(t); strings.IndexFunc(t, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0 {
		s.n++
		out = append(out, t)
	}
	return out
}

// rest gives what is left when the text is complete.
func (s *sentences) rest() []string {
	t := s.buf
	s.buf = ""
	return s.push(nil, t)
}

// cutAt finds the end of the next part, or -1.
func cutAt(t string, early bool) int {
	least := 25
	if early {
		least = 6
	}
	n, comma := 0, -1
	for i, r := range t {
		n++
		end := i + utf8.RuneLen(r)
		next, size := utf8.DecodeRuneInString(t[end:])
		switch {
		case r == '\n':
			if n > least || strings.TrimSpace(t[:end]) == "" {
				return end
			}
		case strings.ContainsRune("。！？", r) && n >= least:
			return end
		case strings.ContainsRune(".!?؟۔।…", r):
			if size == 0 { // more may come: 4.5 or 10.30
				continue
			}
			if n >= least && unicode.IsSpace(next) && !(r == '.' && shortcut.MatchString(t[:end])) {
				return end
			}
		case strings.ContainsRune(",;:،؛–", r) && n > 60 && unicode.IsSpace(next):
			comma = end
		}
		if n > 160 && comma > 0 {
			return comma
		}
		if n > 280 && unicode.IsSpace(r) {
			return end
		}
	}
	return -1
}
