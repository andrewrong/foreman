package server

import (
	"context"
	"net/http"
)

// TierPath is the route of `foreman tier` (D-651).
const TierPath = "/v1/tier" // POST TierCommand

// TierCommand sets the model tier mode; an empty Mode only reads it.
type TierCommand struct {
	Mode string `json:"mode,omitempty"`
}

func (s Source) mountTier(mux *http.ServeMux) {
	jsonPost(mux, TierPath, s.Tier != nil, func(ctx context.Context, c TierCommand) (string, error) {
		return s.Tier(ctx, c.Mode)
	})
}
