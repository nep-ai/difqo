package worker

import (
	"context"
	"log"
	"time"

	"github.com/nep-ai/difqo/internal/store"
)

func RunChiefAttention(ctx context.Context, tasks store.Tasks) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var failing bool
	for {
		refresh, cancel := context.WithTimeout(ctx, 4*time.Second)
		err := tasks.RefreshChiefAttention(refresh)
		cancel()
		if err != nil && ctx.Err() == nil && !failing {
			log.Printf("Chief of Staff attention refresh failed (%T)", err)
		}
		failing = err != nil
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
