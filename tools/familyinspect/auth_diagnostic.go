package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/Laky-64/appleservices/gsa"
)

// Family credentials are checked in a separate, temporary login. Preserve only
// typed status fields; raw errors can contain account details, URLs or tokens.
func familyAuthenticationFailure(err error) error {
	const prefix = "ephemeral FamilyKit authentication failed"
	var auth *gsa.AuthenticationError
	var response interface{ HTTPStatusCode() int }
	var network net.Error
	switch {
	case errors.As(err, &auth):
		stage := "authentication"
		if auth.Operation == "init" || auth.Operation == "complete" {
			stage = auth.Operation
		}
		if auth.HTTPStatus != 0 {
			return fmt.Errorf("%s (GSA %s, HTTP %d, ec=%d)", prefix, stage, auth.HTTPStatus, auth.Code)
		}
		return fmt.Errorf("%s (GSA %s, ec=%d)", prefix, stage, auth.Code)
	case errors.Is(err, context.Canceled):
		return errors.New(prefix + " (canceled)")
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New(prefix + " (timeout)")
	case errors.As(err, &response):
		if status := response.HTTPStatusCode(); status != 0 {
			return fmt.Errorf("%s (HTTP %d, unusable-response)", prefix, status)
		}
		return errors.New(prefix + " (transport-or-unusable-response)")
	case errors.As(err, &network):
		if network.Timeout() {
			return errors.New(prefix + " (network-timeout)")
		}
		return errors.New(prefix + " (network-error)")
	case strings.Contains(err.Error(), "gsa: anisette headers:"):
		return errors.New(prefix + " (authentication-headers-unavailable)")
	default:
		return errors.New(prefix + " (unclassified-local-or-protocol-error)")
	}
}
