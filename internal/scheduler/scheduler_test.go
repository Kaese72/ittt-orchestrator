package scheduler

import (
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Kaese72/huemie-lib/query"
	"github.com/Kaese72/ittt-orchestrator/eventmodels"
	"github.com/Kaese72/ittt-orchestrator/internal/persistence"
	"github.com/Kaese72/ittt-orchestrator/restmodels"
)

// fakeDB records the filters GetRules is called with and returns fixed
// rules. Only the methods HandleDeviceUpdate uses do anything.
type fakeDB struct {
	mu              sync.Mutex
	rules           []restmodels.Rule
	filters         [][]query.Filter
	cooldown        map[int]*time.Time
	schedules       []persistence.RuleSchedule
	scheduleFilters [][]query.Filter
	getRulesCalls   int
	triggerLog      []restmodels.TriggerLogEntry
	nextOccurrence  map[int]*time.Time
}

func (f *fakeDB) InsertTriggerLogEntry(entry restmodels.TriggerLogEntry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.triggerLog = append(f.triggerLog, entry)
	return nil
}
func (f *fakeDB) GetTriggerLog(int, []query.Filter, query.Pagination) ([]restmodels.TriggerLogEntry, int, error) {
	return nil, 0, nil
}
func (f *fakeDB) PruneTriggerLog(time.Time) (int64, error) { return 0, nil }

func (f *fakeDB) GetRules(filters []query.Filter, _ []query.Sort, _ query.Pagination) ([]restmodels.Rule, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filters = append(f.filters, filters)
	f.getRulesCalls++
	return f.rules, len(f.rules), nil
}
func (f *fakeDB) GetRule(int) (restmodels.Rule, error)                { return restmodels.Rule{}, nil }
func (f *fakeDB) CreateRule(restmodels.Rule) (restmodels.Rule, error) { return restmodels.Rule{}, nil }
func (f *fakeDB) UpdateRule(int, restmodels.Rule) (restmodels.Rule, error) {
	return restmodels.Rule{}, nil
}
func (f *fakeDB) DeleteRule(int) error { return nil }
func (f *fakeDB) UpdateNextOccurrence(ruleID int, t *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.nextOccurrence == nil {
		f.nextOccurrence = map[int]*time.Time{}
	}
	f.nextOccurrence[ruleID] = t
	return nil
}
func (f *fakeDB) UpdateCooldownUntil(ruleID int, t *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cooldown[ruleID] = t
	return nil
}

func TestHandleDeviceUpdateLoadsOnlyRelatedRules(t *testing.T) {
	hour := int64(3600)
	db := &fakeDB{
		cooldown: map[int]*time.Time{},
		rules: []restmodels.Rule{
			{
				// A condition on device 7, with a cooldown so it is scheduled
				// rather than evaluated (this test has no orchestrator).
				ID: 1, Enabled: true,
				ConditionTree: &restmodels.ConditionTree{Condition: restmodels.NewConditionUnion(
					restmodels.DeviceAttributeBooleanEqCondition{Type: "device-id-attribute-boolean-eq", ID: 7, Attribute: "active", CooldownSeconds: &hour},
				)},
			},
			{
				// Device 7 is only an action target: related, but its update
				// must not trigger the rule.
				ID: 2, Enabled: true,
				ConditionTree: &restmodels.ConditionTree{Condition: restmodels.NewConditionUnion(
					restmodels.DeviceAttributeBooleanEqCondition{Type: "device-id-attribute-boolean-eq", ID: 9, Attribute: "active", CooldownSeconds: &hour},
				)},
				Actions: []restmodels.Action{{Type: restmodels.ActionTypeDevice, ID: 7, Capability: "activate"}},
			},
		},
	}
	s := New(db, nil)
	defer func() {
		for id := range s.timers {
			s.cancel(id)
		}
	}()

	s.HandleDeviceUpdate(eventmodels.DeviceAttributeUpdate{DeviceID: 7})

	if len(db.filters) != 1 || !reflect.DeepEqual(db.filters[0], DeviceUpdateFilters(7)) {
		t.Fatalf("GetRules filters = %v, want %v", db.filters, DeviceUpdateFilters(7))
	}
	if db.cooldown[1] == nil {
		t.Error("rule 1 (condition on device 7) was not scheduled")
	}
	if _, ok := db.cooldown[2]; ok {
		t.Error("rule 2 (device 7 only an action target) was scheduled")
	}
}

func TestHandleDeviceUpdateLogsCooldown(t *testing.T) {
	hour := int64(3600)
	db := &fakeDB{
		cooldown: map[int]*time.Time{},
		rules: []restmodels.Rule{{
			ID: 1, Enabled: true,
			ConditionTree: &restmodels.ConditionTree{Condition: restmodels.NewConditionUnion(
				restmodels.DeviceAttributeBooleanEqCondition{Type: "device-id-attribute-boolean-eq", ID: 7, Attribute: "active", CooldownSeconds: &hour},
			)},
		}},
	}
	s := New(db, nil)
	defer func() {
		for id := range s.timers {
			s.cancel(id)
		}
	}()

	s.HandleDeviceUpdate(eventmodels.DeviceAttributeUpdate{DeviceID: 7})

	if len(db.triggerLog) != 1 {
		t.Fatalf("trigger log = %+v, want one cooldown entry", db.triggerLog)
	}
	entry := db.triggerLog[0]
	if entry.RuleID != 1 || entry.CreatedAt.IsZero() {
		t.Errorf("entry = %+v, want rule 1 with a created-at", entry)
	}
	if trigger, ok := entry.Trigger.Value().(restmodels.DeviceUpdateTrigger); !ok || trigger.DeviceID != 7 {
		t.Errorf("trigger = %#v, want a device-update trigger from device 7", entry.Trigger.Value())
	}
	if outcome, ok := entry.Outcome.Value().(restmodels.CooldownOutcome); !ok || !outcome.CooldownUntil.Equal(*db.cooldown[1]) {
		t.Errorf("outcome = %#v, want a cooldown until %v", entry.Outcome.Value(), db.cooldown[1])
	}
}

func TestHandleDeviceUpdateIgnoresInvalidDeviceID(t *testing.T) {
	db := &fakeDB{cooldown: map[int]*time.Time{}}
	New(db, nil).HandleDeviceUpdate(eventmodels.DeviceAttributeUpdate{DeviceID: 0})
	if len(db.filters) != 0 {
		t.Fatalf("GetRules called for device 0: %v", db.filters)
	}
}

func (f *fakeDB) GetRuleSchedules(filters []query.Filter) ([]persistence.RuleSchedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scheduleFilters = append(f.scheduleFilters, filters)
	return f.schedules, nil
}

func TestStartSchedulesFromScheduleRowsOnly(t *testing.T) {
	at := time.Now().Add(time.Hour)
	db := &fakeDB{
		cooldown:  map[int]*time.Time{},
		schedules: []persistence.RuleSchedule{{RuleID: 4, NextOccurrence: at}, {RuleID: 9, NextOccurrence: at}},
	}
	s := New(db, nil)
	s.Start()
	defer func() {
		for id := range s.timers {
			s.cancel(id)
		}
	}()

	if db.getRulesCalls != 0 {
		t.Errorf("Start loaded whole rules via GetRules %d time(s)", db.getRulesCalls)
	}
	if len(db.scheduleFilters) != 1 || !reflect.DeepEqual(db.scheduleFilters[0], StartupFilters()) {
		t.Fatalf("GetRuleSchedules filters = %v, want %v", db.scheduleFilters, StartupFilters())
	}
	if _, ok := s.timers[4]; !ok {
		t.Error("rule 4 not scheduled")
	}
	if _, ok := s.timers[9]; !ok {
		t.Error("rule 9 not scheduled")
	}
}

// A cooldown postponement is the rule's next evaluation, so it must be stored
// as next_occurrence: that is what Start restores after a restart.
func TestCooldownPersistsNextOccurrence(t *testing.T) {
	hour := int64(3600)
	db := &fakeDB{
		cooldown: map[int]*time.Time{},
		rules: []restmodels.Rule{{
			ID: 1, Enabled: true,
			ConditionTree: &restmodels.ConditionTree{Condition: restmodels.NewConditionUnion(
				restmodels.DeviceAttributeBooleanEqCondition{Type: "device-id-attribute-boolean-eq", ID: 7, Attribute: "active", CooldownSeconds: &hour},
			)},
		}},
	}
	s := New(db, nil)
	defer func() {
		for id := range s.timers {
			s.cancel(id)
		}
	}()

	s.HandleDeviceUpdate(eventmodels.DeviceAttributeUpdate{DeviceID: 7})

	got := db.nextOccurrence[1]
	if got == nil || !got.Equal(*db.cooldown[1]) {
		t.Fatalf("next occurrence = %v, want the cooldown expiry %v", got, db.cooldown[1])
	}
	if !s.timers[1].at.Equal(*got) {
		t.Errorf("timer at %v, stored next occurrence %v", s.timers[1].at, *got)
	}
}

// An evaluation without a next occurrence clears the schedule, unless an
// evaluation was scheduled for later in the meantime (e.g. by a cooldown).
func TestUnscheduleUnlessPending(t *testing.T) {
	db := &fakeDB{cooldown: map[int]*time.Time{}}
	s := New(db, nil)
	defer func() {
		for id := range s.timers {
			s.cancel(id)
		}
	}()

	later := time.Now().Add(time.Hour)
	s.scheduleAt(1, later, restmodels.ScheduleTrigger{Type: restmodels.TriggerSchedule})
	s.unscheduleUnlessPending(1)
	if _, ok := s.timers[1]; !ok || db.nextOccurrence[1] == nil || !db.nextOccurrence[1].Equal(later) {
		t.Errorf("pending evaluation dropped: timer present %v, next occurrence %v", ok, db.nextOccurrence[1])
	}

	// A fired (past) timer is the one that just evaluated: clear it.
	s.cancel(2)
	db.nextOccurrence[2] = &later
	s.timers[2] = scheduledEvaluation{timer: time.NewTimer(time.Hour), at: time.Now().Add(-time.Second)}
	s.unscheduleUnlessPending(2)
	if _, ok := s.timers[2]; ok {
		t.Error("fired timer not removed")
	}
	if db.nextOccurrence[2] != nil {
		t.Errorf("next occurrence = %v, want cleared", db.nextOccurrence[2])
	}

	// No timer at all: clear the stored value.
	db.nextOccurrence[3] = &later
	s.unscheduleUnlessPending(3)
	if db.nextOccurrence[3] != nil {
		t.Errorf("next occurrence = %v, want cleared", db.nextOccurrence[3])
	}
}
