package api

import (
	"strings"
	"testing"
)

func TestMailWords(t *testing.T) {
	got := mailWords("Code **<b>X</b>** at https://a.test/x?a=1&b=\"2 now\nbye", "#111")
	for _, w := range []string{`<b>&lt;b&gt;X&lt;/b&gt;</b>`, `<a href="https://a.test/x?a=1&amp;b=" style="color:#111">`, "<br>bye"} {
		if !strings.Contains(got, w) {
			t.Errorf("%s is missing in %s", w, got)
		}
	}
	if strings.Contains(got, `<b>X`) || strings.Contains(mailText("a **b** c", "", ""), "*") {
		t.Error(got)
	}
}
