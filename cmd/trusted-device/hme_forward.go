package main

import (
	"strings"

	"github.com/Laky-64/appleservices/icloud"
)

func ownICloudForwardTarget(info *icloud.HideMyEmailInfo) string {
	if info == nil {
		return ""
	}
	targets := map[string]bool{}
	for _, email := range info.ForwardToEmails {
		email = strings.ToLower(strings.TrimSpace(email))
		if strings.Count(email, "@") != 1 || !strings.HasSuffix(email, "@icloud.com") || email == "@icloud.com" {
			continue
		}
		alias := false
		for _, item := range info.Aliases {
			if strings.EqualFold(item.Email, email) {
				alias = true
			}
		}
		if !alias {
			targets[email] = true
		}
	}
	if len(targets) == 1 {
		for target := range targets {
			return target
		}
	}
	return ""
}

func hmeForwardMatches(info *icloud.HideMyEmailInfo, target string) bool {
	if info == nil || !strings.EqualFold(info.SelectedForward, target) {
		return false
	}
	for _, item := range info.Aliases {
		if item.Active && !strings.EqualFold(item.ForwardToEmail, target) {
			return false
		}
	}
	return true
}
