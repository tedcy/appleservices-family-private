package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/Laky-64/appleservices/gsa"
)

type familyHTTPFailure int

func (e familyHTTPFailure) Error() string       { return "private@example.test private-token" }
func (e familyHTTPFailure) HTTPStatusCode() int { return int(e) }

func TestFamilyAuthenticationDiagnosticPreservesCodesWithoutAccountData(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"gsa-init", &gsa.AuthenticationError{Operation: "init", Code: -20101, ServerMessage: "private@example.test private-password"}, "GSA init, ec=-20101"},
		{"gsa-complete", fmt.Errorf("private-cookie: %w", &gsa.AuthenticationError{Operation: "complete", HTTPStatus: 400, Code: -22406, Protocol: "private-token", ServerMessage: "private-password"}), "GSA complete, HTTP 400, ec=-22406"},
		{"untrusted-operation", &gsa.AuthenticationError{Operation: "private@example.test", Code: -29004}, "GSA authentication, ec=-29004"},
		{"http", familyHTTPFailure(503), "HTTP 503, unusable-response"},
		{"unusable", familyHTTPFailure(0), "transport-or-unusable-response"},
		{"timeout", context.DeadlineExceeded, "timeout"},
		{"canceled", context.Canceled, "canceled"},
		{"network-timeout", &net.DNSError{Err: "private-token", Name: "private@example.test", IsTimeout: true}, "network-timeout"},
		{"network-error", &net.DNSError{Err: "private-token", Name: "private@example.test"}, "network-error"},
		{"headers", errors.New("gsa: anisette headers: private-token private@example.test"), "authentication-headers-unavailable"},
		{"unknown", errors.New("private-password private@example.test private-token"), "unclassified-local-or-protocol-error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := familyAuthenticationFailure(tc.err).Error()
			if !strings.Contains(got, tc.want) || !strings.HasPrefix(got, "ephemeral FamilyKit authentication failed") {
				t.Fatalf("missing safe diagnostic: %q", got)
			}
			if strings.Contains(got, "private") || strings.ContainsAny(got, "@\r\n") || len(got) > 200 {
				t.Fatal("diagnostic leaked raw error data or exceeded the UI limit")
			}
		})
	}
}
