package scheduler

import (
	"context"
	"fmt"
	"time"

	log "github.com/Kaese72/huemie-lib/logging"
	"github.com/Kaese72/ittt-orchestrator/internal/persistence"
)

// triggerLogPruneInterval is how often StartTriggerLogPruner deletes expired
// trigger log entries.
const triggerLogPruneInterval = time.Hour

// StartTriggerLogPruner deletes trigger log entries older than retentionDays
// now and then every triggerLogPruneInterval, until ctx is done. With
// retentionDays <= 0 entries are kept forever and nothing is started.
func StartTriggerLogPruner(ctx context.Context, db persistence.PersistenceDB, retentionDays int) {
	if retentionDays <= 0 {
		log.Info("trigger log retention disabled, entries are kept forever", map[string]interface{}{})
		return
	}
	retention := time.Duration(retentionDays) * 24 * time.Hour
	go func() {
		ticker := time.NewTicker(triggerLogPruneInterval)
		defer ticker.Stop()
		for {
			pruneTriggerLog(db, time.Now().Add(-retention))
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func pruneTriggerLog(db persistence.PersistenceDB, olderThan time.Time) {
	deleted, err := db.PruneTriggerLog(olderThan)
	if err != nil {
		log.Error(fmt.Sprintf("failed to prune trigger log: %s", err.Error()), map[string]interface{}{})
		return
	}
	if deleted > 0 {
		log.Info(fmt.Sprintf("pruned %d trigger log entries older than %s", deleted, olderThan.UTC().Format(time.RFC3339)), map[string]interface{}{})
	}
}
