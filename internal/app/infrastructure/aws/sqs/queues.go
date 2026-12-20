package sqs

import (
	"fmt"
	"net/url"
	"strings"
)

type Queues struct {
	Incidents  string
	Deliveries string
	Errors     string
}

func (q Queues) Validate() error {
	missing := make([]string, 0)
	for name, rawURL := range map[string]string{
		"incidents":  q.Incidents,
		"deliveries": q.Deliveries,
		"errors":     q.Errors,
	} {
		if strings.TrimSpace(rawURL) == "" {
			missing = append(missing, name)
			continue
		}
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return fmt.Errorf("invalid SQS %s queue URL %q", name, rawURL)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing SQS queue URLs: %s", strings.Join(missing, ", "))
	}
	return nil
}

func (q Queues) All() []string {
	return []string{q.Incidents, q.Deliveries, q.Errors}
}
