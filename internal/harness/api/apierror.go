package api

import (
	"regexp"
	"strings"
)

// A session can end on an error of the model API instead of a result: the
// final result event then has is_error set and the error text as its result.
// Some of those pass by themselves (the API was overloaded, a connection
// dropped) and one more launch of the same session is worth it (D-141 3);
// others (credentials, a malformed request, a rate limit that needs its
// window to reset) are not.

func retryablePatterns() []*regexp.Regexp {
	return []*regexp.Regexp{
		regexp.MustCompile(`\b(408|500|502|503|504|529)\b`),
		regexp.MustCompile(`(?i)overloaded_error|"type"\s*:\s*"api_error"|internal server error|service unavailable|bad gateway|gateway time-?out`),
		regexp.MustCompile(`(?i)unable to connect|ECONNRESET|ETIMEDOUT|EAI_AGAIN|socket hang up|connection (reset|closed|error)|fetch failed`),
	}
}

func nonRetryablePatterns() []*regexp.Regexp {
	return []*regexp.Regexp{
		regexp.MustCompile(`\b(400|401|403|404|413|429)\b`),
		regexp.MustCompile(`(?i)not logged in|invalid api key|authentication_error|permission_error|invalid_request_error|rate_limit_error|credit balance|usage limit`),
	}
}

// RetryableAPIError reports whether a result event is a retryable API error
// and returns the first line of its text as the reason. Credentials, request
// and rate-limit errors are never retryable, even when their text also
// mentions a retryable code.
func RetryableAPIError(r ResultEvent) (reason string, ok bool) {
	if !r.IsError {
		return "", false
	}
	for _, re := range nonRetryablePatterns() {
		if re.MatchString(r.Text) {
			return "", false
		}
	}
	for _, re := range retryablePatterns() {
		if re.MatchString(r.Text) {
			first, _, _ := strings.Cut(strings.TrimSpace(r.Text), "\n")
			return first, true
		}
	}
	return "", false
}
