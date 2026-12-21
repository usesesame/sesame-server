package httpapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
)

type MailDomains struct {
	Name    string            `json:"name"`
	Allowed string            `json:"allowed"`
	Relay   string            `json:"relay"`
	Records map[string]string `json:"records,omitempty"`
}

func (c Config) mailDomains(raw jsontext.Value) (*MailDomains, OperationalStatus) {
	expected := strings.TrimPrefix(c.MailOrigin, "https://")
	result := &MailDomains{Name: expected, Allowed: "unknown", Relay: "unknown"}
	if c.MailDir != nil {
		result.Allowed = "mismatch"
		if domains := c.MailDir.SystemDomains(); len(domains) == 1 && domains[0] == expected {
			result.Allowed = "match"
		}
	}
	var sample struct {
		Domain  string            `json:"domain"`
		Relay   string            `json:"relay"`
		Records map[string]string `json:"records"`
	}
	if json.Unmarshal(raw, &sample) == nil && sample.Domain == expected {
		switch sample.Relay {
		case "disabled", "unexpected":
			result.Relay = sample.Relay
		}
		result.Records = domainRecords(sample.Records)
	}
	status := OperationalReady
	if result.Allowed == "unknown" || result.Relay == "unknown" || result.Records == nil {
		status = OperationalUnavailable
	}
	for _, state := range result.Records {
		switch state {
		case "missing", "mismatch":
			return result, OperationalDegraded
		case "unknown":
			status = OperationalUnavailable
		}
	}
	if result.Allowed == "mismatch" || result.Relay == "unexpected" {
		status = OperationalDegraded
	}
	return result, status
}

func domainRecords(records map[string]string) map[string]string {
	result := make(map[string]string)
	add := func(key string) {
		switch state := records[key]; state {
		case "match", "missing", "mismatch", "unknown":
			result[key] = state
		default:
			result[key] = "unknown"
		}
	}
	add("DMARC")
	for _, host := range []string{"web", "account", "api", "mx1"} {
		for _, kind := range []string{"A", "AAAA", "CNAME", "MX", "SPF"} {
			add(host + "." + kind)
		}
	}
	return result
}
