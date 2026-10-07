// Package reqctx carries per-request values that have to survive a call boundary
// with a fixed signature.
//
// The generation pipeline is invoked through an interface that predates any notion
// of an HTTP request, so the caller's address cannot be passed as an argument
// without changing every implementation of it. It still has to reach the billing
// gate: the gate resolves a pricing tier from the address, and a placeholder
// there silently records every turn at the wrong tier.
package reqctx

import "context"

type key struct{}

// WithClientIP returns a context carrying the caller's address.
func WithClientIP(ctx context.Context, ip string) context.Context {
	if ip == "" {
		return ctx
	}
	return context.WithValue(ctx, key{}, ip)
}

// ClientIP reads the caller's address, or "" when the call did not come from an
// HTTP request.
func ClientIP(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	ip, _ := ctx.Value(key{}).(string)
	return ip
}
