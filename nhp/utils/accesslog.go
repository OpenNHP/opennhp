package utils

import (
	"fmt"
	"io"
	"time"

	"github.com/gin-gonic/gin"
)

// AccessLog writes one line per HTTP request. Unlike gin's logger it writes the
// route pattern and not the URL, because path parameters and query strings can
// hold access tokens and passwords.
func AccessLog(w io.Writer) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		start := time.Now()
		ctx.Next()

		route := ctx.FullPath()
		if route == "" {
			route = "(no route)"
		}
		_, _ = fmt.Fprintf(w, "%s [HTTP] %d | %v | %s | %s %s\n",
			start.Format("2006/01/02 15:04:05"), ctx.Writer.Status(), time.Since(start), ctx.ClientIP(), logMethod(ctx.Request.Method), route)
	}
}

// logMethod returns the request method, or OTHER for one the client made up.
func logMethod(method string) string {
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE":
		return method
	}
	return "OTHER"
}
