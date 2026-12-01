package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"

	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/clientaddr"
)

func clientRateLimitPattern(pepper, remoteAddr string) string {
	client := clientaddr.Resolve(&http.Request{RemoteAddr: remoteAddr}, nil).LimitKey()
	return "%:client:" + adminstore.HashIP(client, pepper)[:32]
}

func forgetClientRateLimits(db *sql.DB, pepper string, remoteAddrs ...string) error {
	for _, address := range remoteAddrs {
		if _, err := db.ExecContext(context.Background(), `DELETE FROM sesame_rate_limits WHERE key LIKE $1`, clientRateLimitPattern(pepper, address)); err != nil {
			return err
		}
	}
	return nil
}

func numberedAddresses(prefix string, count int64) []string {
	addresses := make([]string, 0, count)
	for index := int64(1); index <= count; index++ {
		addresses = append(addresses, fmt.Sprintf("%s%d", prefix, index))
	}
	return addresses
}
