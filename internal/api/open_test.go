package api

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every address of the API is in the guide, and nothing else.
func TestGuide(t *testing.T) {
	seen := []string{}
	files, _ := os.ReadDir(".")
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f.Name())
		for _, m := range regexp.MustCompile(`s\.v1\("([^"]+)", "([^"]*)"`).FindAllStringSubmatch(string(b), -1) {
			seen = append(seen, m[1]+" "+m[2])
		}
	}
	docs := []string{}
	for _, d := range apiDocs {
		docs = append(docs, d.Call+" "+d.Scope)
		for _, x := range []string{d.Body, d.Reply} {
			if x != "" && !json.Valid([]byte(x)) {
				t.Errorf("%s: the example is no JSON", d.Call)
			}
		}
	}
	for _, x := range seen {
		if !slices.Contains(docs, x) {
			t.Errorf("not in the guide: %s", x)
		}
	}
	for _, x := range docs {
		if !slices.Contains(seen, x) {
			t.Errorf("in the guide, but not in the API: %s", x)
		}
	}
	for _, e := range WebhookEvents {
		if x, ok := eventInfo[e]; !ok || x.About == "" || len(x.Sample) == 0 {
			t.Errorf("event %s has no example", e)
		}
	}
	for _, x := range scopeNames {
		if _, ok := scopeModule[x]; !ok {
			t.Errorf("scope %s has no module", x)
		}
	}
}

func TestChatText(t *testing.T) {
	for _, e := range WebhookEvents {
		b, _ := json.Marshal(eventInfo[e].Sample)
		s := chatText(e, b)
		if len(s) < 8 || strings.Contains(s, "%!") || strings.Contains(s, "map[") || strings.Contains(s, "  ") {
			t.Errorf("%s: %q", e, s)
		}
	}
	b, _ := json.Marshal(chatBody("slack", "message.received", json.RawMessage(`{"name":"A","channel":"whatsapp","text":"<!channel> & hi"}`)))
	if strings.Contains(string(b), "<!") || !strings.Contains(string(b), "lt;!channel") {
		t.Errorf("a customer can call the whole channel: %s", b)
	}
	b, _ = json.Marshal(chatBody("discord", "message.received", json.RawMessage(`{"text":"@everyone"}`)))
	if !strings.Contains(string(b), `"parse":[]`) {
		t.Errorf("discord: %s", b)
	}
}
