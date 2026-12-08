package client

import (
	"context"

	"github.com/andrewrong/foreman/internal/api/server"
)

// Prod forwards one `foreman prod` call to foremand and returns its output
// (D-335). There is no fallback: foremand down is an error.
func Prod(ctx context.Context, socket string, r server.ProdRequest) (string, error) {
	return post(ctx, socket, server.ProdPath, r)
}
