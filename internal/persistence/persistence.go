package persistence

import (
	"time"

	"github.com/Kaese72/huemie-lib/query"
	"github.com/Kaese72/ittt-orchestrator/restmodels"
)

// PersistenceDB is the interface all persistence implementations must satisfy
type PersistenceDB interface {
	// GetRules returns the page of rules matching filters and ordered by
	// sorts (or the implementation's default order if sorts is empty), along
	// with the total number of rules matching filters (ignoring pagination).
	GetRules(filters []query.Filter, sorts []query.Sort, pagination query.Pagination) ([]restmodels.Rule, int, error)
	GetRule(id int) (restmodels.Rule, error)
	CreateRule(rule restmodels.Rule) (restmodels.Rule, error)
	UpdateRule(id int, rule restmodels.Rule) (restmodels.Rule, error)
	DeleteRule(id int) error
	UpdateNextOccurrence(ruleID int, t *time.Time) error
	UpdateCooldownUntil(ruleID int, t *time.Time) error
	// GetRuleSchedules returns just the ID and next occurrence of every rule
	// matching filters (the same filters as GetRules) -- no condition tree or
	// actions -- for seeding scheduler timers cheaply. Rules without a next
	// occurrence are left out regardless of filters.
	GetRuleSchedules(filters []query.Filter) ([]RuleSchedule, error)

	// InsertTriggerLogEntry stores entry (ID ignored). Written only by rule-state.
	InsertTriggerLogEntry(entry restmodels.TriggerLogEntry) error
	// GetTriggerLog returns the page of ruleID's trigger log entries matching
	// filters, newest first, along with the total number matching filters.
	GetTriggerLog(ruleID int, filters []query.Filter, pagination query.Pagination) ([]restmodels.TriggerLogEntry, int, error)
	// PruneTriggerLog deletes every trigger log entry created before
	// olderThan and returns how many it deleted.
	PruneTriggerLog(olderThan time.Time) (int64, error)
}

// RuleSchedule is the scheduling-relevant part of a rule.
type RuleSchedule struct {
	RuleID         int
	NextOccurrence time.Time
}
