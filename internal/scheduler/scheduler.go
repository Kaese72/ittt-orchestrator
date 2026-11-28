package scheduler

import (
	"fmt"
	"strconv"
	"sync"
	"time"

	log "github.com/Kaese72/huemie-lib/logging"
	"github.com/Kaese72/huemie-lib/query"
	"github.com/Kaese72/ittt-orchestrator/eventmodels"
	"github.com/Kaese72/ittt-orchestrator/internal/orchestrator"
	"github.com/Kaese72/ittt-orchestrator/internal/persistence"
	"github.com/Kaese72/ittt-orchestrator/restmodels"
)

// Scheduler maintains per-rule timers and fires rule evaluation at each rule's
// next occurrence. It is the sole owner of scheduling state and is updated
// through RabbitMQ rule events and device-update events.
type Scheduler struct {
	db     persistence.PersistenceDB
	orch   *orchestrator.Orchestrator
	mu     sync.Mutex
	timers map[int]*time.Timer
}

func New(db persistence.PersistenceDB, orch *orchestrator.Orchestrator) *Scheduler {
	return &Scheduler{
		db:     db,
		orch:   orch,
		timers: make(map[int]*time.Timer),
	}
}

// Start seeds the initial schedule from next_occurrence stored in the database.
// Call this once after the scheduler is wired up. It reads only the ID and
// next occurrence of the enabled rules that have one (StartupFilters), not
// whole rules: a timer needs nothing else, and the rule itself is loaded
// fresh when the timer fires.
func (s *Scheduler) Start() {
	schedules, err := s.db.GetRuleSchedules(StartupFilters())
	if err != nil {
		log.Error(fmt.Sprintf("scheduler start: failed to load rule schedules: %s", err.Error()), map[string]interface{}{})
		return
	}
	for _, schedule := range schedules {
		s.scheduleAt(schedule.RuleID, schedule.NextOccurrence, restmodels.ScheduleTrigger{Type: restmodels.TriggerSchedule})
	}
}

// StartupFilters selects the rules Start schedules: enabled ones with a next
// occurrence. Exported, like DeviceUpdateFilters, so the persistence tests
// can check the fields and operators are accepted there.
func StartupFilters() []query.Filter {
	return []query.Filter{
		{Field: "enabled", Operator: "bool-eq", Value: "true"},
		{Field: "next-occurence", Operator: "is-null", Value: "false"},
	}
}

// HandleRuleEvent is called by the RabbitMQ consumer whenever a rule is
// created, updated, or deleted. On upsert the rule is evaluated immediately
// so the new or changed rule takes effect without delay.
func (s *Scheduler) HandleRuleEvent(event eventmodels.RuleEvent) {
	switch event.Event {
	case "upsert":
		rule, err := s.db.GetRule(event.RuleID)
		if err != nil {
			log.Error(fmt.Sprintf("scheduler: failed to load rule %d: %s", event.RuleID, err.Error()), map[string]interface{}{})
			return
		}
		if !rule.Enabled {
			s.cancel(event.RuleID)
			return
		}
		s.scheduleAt(event.RuleID, time.Now(), restmodels.RuleUpsertTrigger{Type: restmodels.TriggerRuleUpsert})
	case "deleted":
		s.cancel(event.RuleID)
	default:
		log.Error(fmt.Sprintf("scheduler: unknown rule event %q for rule %d", event.Event, event.RuleID), map[string]interface{}{})
	}
}

// HandleDeviceUpdate is called for every device attribute update received from
// the event bus. It finds rules that reference the updated device. If the matching
// condition has a cooldown, the rule is scheduled to re-evaluate after the cooldown
// expires (and the postponement is recorded in the trigger log); otherwise it
// is evaluated immediately.
//
// Only enabled rules whose related-devices include the device are loaded, so
// an update costs a lookup of the rules involving that device rather than a
// load of every rule. related-devices also lists devices a rule only targets
// with an action, so each candidate is still checked for a condition on the
// device: an update from a device the rule merely controls must not trigger
// it.
func (s *Scheduler) HandleDeviceUpdate(update eventmodels.DeviceAttributeUpdate) {
	if update.DeviceID <= 0 {
		// Not a real device ID, so no rule can refer to it (and the
		// related-devices filter would reject it).
		return
	}
	rules, _, err := s.db.GetRules(DeviceUpdateFilters(update.DeviceID), nil, query.Pagination{})
	if err != nil {
		log.Error(fmt.Sprintf("scheduler: failed to load rules for device update: %s", err.Error()), map[string]interface{}{})
		return
	}
	for _, rule := range rules {
		if !rule.Enabled || rule.ConditionTree == nil {
			continue
		}
		if !referencesDevice(*rule.ConditionTree, update.DeviceID) {
			continue
		}
		maxCooldown := rule.ConditionTree.MaxCooldownForDevice(update.DeviceID)
		if maxCooldown > 0 {
			cooldownUntil := time.Now().Add(time.Duration(maxCooldown) * time.Second)
			if rule.CooldownUntil != nil && rule.CooldownUntil.After(cooldownUntil) {
				cooldownUntil = *rule.CooldownUntil
			}
			if err := s.db.UpdateCooldownUntil(rule.ID, &cooldownUntil); err != nil {
				log.Error(fmt.Sprintf("scheduler: failed to set cooldown for rule %d: %s", rule.ID, err.Error()), map[string]interface{}{})
				continue
			}
			log.Info(fmt.Sprintf("scheduler: rule %d cooldown set, will re-evaluate at %s", rule.ID, cooldownUntil.UTC().Format(time.RFC3339)), map[string]interface{}{})
			orchestrator.WriteTriggerLog(s.db, restmodels.TriggerLogEntry{
				RuleID:  rule.ID,
				Trigger: restmodels.NewTriggerUnion(restmodels.DeviceUpdateTrigger{Type: restmodels.TriggerDeviceUpdate, DeviceID: update.DeviceID}),
				Outcome: restmodels.NewOutcomeUnion(restmodels.CooldownOutcome{Type: restmodels.OutcomeCooldown, CooldownUntil: cooldownUntil}),
			})
			s.scheduleAt(rule.ID, cooldownUntil, restmodels.CooldownExpiredTrigger{Type: restmodels.TriggerCooldownExpired, DeviceID: update.DeviceID})
		} else {
			s.evaluate(rule.ID, time.Now(), restmodels.DeviceUpdateTrigger{Type: restmodels.TriggerDeviceUpdate, DeviceID: update.DeviceID})
		}
	}
}

// scheduleAt sets (or resets) the timer for ruleID to fire at the given time.
// trigger is what the evaluation it fires is recorded as in the trigger log.
func (s *Scheduler) scheduleAt(ruleID int, at time.Time, trigger restmodels.Trigger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.timers[ruleID]; ok {
		t.Stop()
	}
	delay := time.Until(at)
	if delay < 0 {
		delay = 0
	}
	log.Info(
		fmt.Sprintf("scheduling rule %d in %s (at %s)", ruleID, delay.Round(time.Second), at.UTC().Format(time.RFC3339)),
		map[string]interface{}{},
	)
	s.timers[ruleID] = time.AfterFunc(delay, func() { s.evaluate(ruleID, at, trigger) })
}

// cancel stops and removes the timer for ruleID.
func (s *Scheduler) cancel(ruleID int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.timers[ruleID]; ok {
		t.Stop()
		delete(s.timers, ruleID)
	}
}

// evaluate assesses a rule at the given time, triggers actions if conditions are
// met, persists the new next_occurrence, and reschedules the timer if needed.
func (s *Scheduler) evaluate(ruleID int, evalTime time.Time, trigger restmodels.Trigger) {
	result, err := s.orch.EvaluateAndTrigger(ruleID, evalTime, trigger)
	if err != nil {
		log.Error(fmt.Sprintf("scheduler: evaluation of rule %d failed: %s", ruleID, err.Error()), map[string]interface{}{})
		return
	}
	log.Info(fmt.Sprintf("scheduler: rule %d evaluated: result=%v", ruleID, result.Result), map[string]interface{}{})
	if err := s.db.UpdateNextOccurrence(ruleID, result.NextOccurrence); err != nil {
		log.Error(fmt.Sprintf("scheduler: failed to persist next occurrence for rule %d: %s", ruleID, err.Error()), map[string]interface{}{})
	}
	if result.NextOccurrence != nil {
		s.scheduleAt(ruleID, *result.NextOccurrence, restmodels.ScheduleTrigger{Type: restmodels.TriggerSchedule})
	}
}

// DeviceUpdateFilters selects the rules a device update can affect: enabled,
// and referring to the device (see restmodels.Rule.RelatedIDs). The same
// filter fields the REST API exposes, defined in the persistence layer
// (exported so its tests can check they are accepted there).
func DeviceUpdateFilters(deviceID int) []query.Filter {
	return []query.Filter{
		{Field: "related-devices", Operator: "in", Value: strconv.Itoa(deviceID)},
		{Field: "enabled", Operator: "bool-eq", Value: "true"},
	}
}

// referencesDevice reports whether the tree contains any condition that references deviceID.
func referencesDevice(tree restmodels.ConditionTree, deviceID int) bool {
	for _, id := range tree.DeviceReferences() {
		if id == deviceID {
			return true
		}
	}
	return false
}
