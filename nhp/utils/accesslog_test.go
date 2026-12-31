package utils

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAccessLogOmitsURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var out bytes.Buffer
	engine := gin.New()
	engine.Use(AccessLog(&out))
	engine.GET("/refresh/:token", func(ctx *gin.Context) { ctx.Status(http.StatusNoContent) })

	for _, target := range []string{"/refresh/SECRET?password=SECRET", "/SECRET?password=SECRET"} {
		engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}
	got := out.String()
	if strings.Contains(got, "SECRET") {
		t.Errorf("the access log contains part of the URL:\n%s", got)
	}
	for _, want := range []string{"204", "GET /refresh/:token\n", "404", "GET (no route)\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the access log lacks %q:\n%s", want, got)
		}
	}
}
