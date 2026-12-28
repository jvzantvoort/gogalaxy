package galaxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	closed := httptest.NewServer(answer(200, ""))
	closed.Close()
	for name, c := range map[string]struct {
		h      http.HandlerFunc
		reason string
	}{
		"works":         {answer(200, `{"available_versions":{"v3":"v3/"}}`), ""},
		"no such API":   {answer(200, `{"available_versions":{"v1":"v1/"}}`), "does not offer the API that is needed"},
		"other server":  {answer(200, "<html>"), "is not a Galaxy server"},
		"other JSON":    {answer(200, "{}"), "is not a Galaxy server"},
		"nothing there": {answer(404, ""), "is not a Galaxy server"},
		"refused":       {answer(403, ""), "answers with status 403"},
		"down":          {nil, "cannot be reached"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			url := closed.URL
			if c.h != nil {
				srv := httptest.NewServer(c.h)
				defer srv.Close()
				url = srv.URL
			}
			err := Check(t.Context(), url, "v3")
			if (err == nil) != (c.reason == "") {
				t.Fatal(err)
			}
			if err != nil {
				if got := Reason(err); got != c.reason || strings.Contains(got, "127.0.0.1") {
					t.Errorf("got %q for %v", got, err)
				}
			}
		})
	}
}
