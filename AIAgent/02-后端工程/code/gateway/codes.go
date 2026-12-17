package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
)

// 与 16-口径总表.md §3、language-skeletons.md 6.11 同一组，不增不减。
var PublicCodes = []string{
	"unauthorized",
	"rate_limited",
	"blocked_lexicon",
	"policy_denied",
	"policy_unavailable",
	"waiting_approval",
	"content_blocked",
	"context_too_long",
	"model_unavailable",
	"degraded_bm25",
	"task_not_found",
	"budget_exceeded",
}

var errUnknownCode = errors.New("unknown public code")

func publicSet() map[string]struct{} {
	set := make(map[string]struct{}, len(PublicCodes))
	for _, code := range PublicCodes {
		set[code] = struct{}{}
	}
	return set
}

func writeCode(w http.ResponseWriter, code string) error {
	if _, ok := publicSet()[code]; !ok {
		return errUnknownCode
	}
	status := http.StatusBadRequest
	switch code {
	case "unauthorized":
		status = http.StatusUnauthorized
	case "rate_limited":
		status = http.StatusTooManyRequests
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func writeStatus(w http.ResponseWriter, status int) {
	w.WriteHeader(status)
}
