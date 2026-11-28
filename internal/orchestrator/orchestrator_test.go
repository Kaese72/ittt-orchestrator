package orchestrator

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Kaese72/ittt-orchestrator/internal/devicestore"
	"github.com/Kaese72/ittt-orchestrator/internal/persistence"
	"github.com/Kaese72/ittt-orchestrator/restmodels"
)

// fakeDB serves one rule and records trigger log entries. The embedded nil
// interface makes any other method panic.
type fakeDB struct {
	persistence.PersistenceDB
	rule       restmodels.Rule
	triggerLog []restmodels.TriggerLogEntry
}

func (f *fakeDB) GetRule(int) (restmodels.Rule, error)      { return f.rule, nil }
func (f *fakeDB) UpdateCooldownUntil(int, *time.Time) error { return nil }
func (f *fakeDB) InsertTriggerLogEntry(entry restmodels.TriggerLogEntry) error {
	f.triggerLog = append(f.triggerLog, entry)
	return nil
}

// fakeDeviceStore serves fixed devices; triggering capability "fail" fails.
type fakeDeviceStore struct {
	devices   map[int]devicestore.Device
	triggered []string
}

func (f *fakeDeviceStore) GetDevice(id int) (devicestore.Device, error) {
	device, ok := f.devices[id]
	if !ok {
		return devicestore.Device{}, errors.New("not found")
	}
	return device, nil
}
func (f *fakeDeviceStore) TriggerDeviceCapability(_ int, capability string, _ map[string]any) error {
	f.triggered = append(f.triggered, capability)
	if capability == "fail" {
		return errors.New("rejected")
	}
	return nil
}
func (f *fakeDeviceStore) TriggerGroupCapability(_ int, capability string, _ map[string]any) error {
	f.triggered = append(f.triggered, capability)
	return nil
}

func boolPtr(b bool) *bool { return &b }

func boolEq(deviceID int, attribute string, value bool) restmodels.ConditionUnion {
	return restmodels.NewConditionUnion(restmodels.DeviceAttributeBooleanEqCondition{
		Type: "device-id-attribute-boolean-eq", ID: deviceID, Attribute: attribute, Boolean: value,
	})
}

func newStore() *fakeDeviceStore {
	return &fakeDeviceStore{devices: map[int]devicestore.Device{
		7: {ID: 7, Attributes: []devicestore.Attribute{
			{Name: "active", Boolean: boolPtr(true)},
			{Name: "unrelated", Boolean: boolPtr(false)},
		}},
	}}
}

func TestEvaluateAndTriggerLogsTrueEvaluation(t *testing.T) {
	db := &fakeDB{rule: restmodels.Rule{
		ID: 3, Enabled: true,
		// device 7.active OR device 7.missing (no such attribute) OR device 99
		// (can't be fetched): true, and the log shows all three reads.
		ConditionTree: &restmodels.ConditionTree{
			Condition: boolEq(7, "active", true),
			Or: &restmodels.ConditionTree{
				Condition: boolEq(7, "missing", true),
				Or:        &restmodels.ConditionTree{Condition: boolEq(99, "active", true)},
			},
		},
		Actions: []restmodels.Action{
			{ActionID: 1, Type: restmodels.ActionTypeDevice, ID: 8, Capability: "activate"},
			{ActionID: 2, Type: restmodels.ActionTypeDevice, ID: 8, Capability: "fail"},
		},
	}}
	store := newStore()
	evalTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	trigger := restmodels.DeviceUpdateTrigger{Type: restmodels.TriggerDeviceUpdate, DeviceID: 7}

	result, err := New(db, store).EvaluateAndTrigger(3, evalTime, trigger)
	if err != nil || !result.Result {
		t.Fatalf("result = %+v, err = %v; want true", result, err)
	}
	if len(db.triggerLog) != 1 {
		t.Fatalf("trigger log = %+v, want one entry", db.triggerLog)
	}
	entry := db.triggerLog[0]
	if entry.RuleID != 3 || entry.CreatedAt.IsZero() || entry.Trigger.Value() != restmodels.Trigger(trigger) {
		t.Errorf("entry = %+v", entry)
	}
	outcome, ok := entry.Outcome.Value().(restmodels.EvaluatedOutcome)
	if !ok {
		t.Fatalf("outcome = %#v, want an EvaluatedOutcome", entry.Outcome.Value())
	}
	if !outcome.Result || !outcome.EvaluatedAt.Equal(evalTime) {
		t.Errorf("outcome = %+v, want true at %v", outcome, evalTime)
	}
	wantStates := restmodels.TriggerState{Devices: []restmodels.DeviceState{
		{ID: 7, Attributes: []devicestore.Attribute{{Name: "active", Boolean: boolPtr(true)}}, MissingAttributes: []string{"missing"}},
		{ID: 99, Error: "not found"},
	}}
	if !reflect.DeepEqual(outcome.States, wantStates) {
		t.Errorf("states = %+v, want %+v", outcome.States, wantStates)
	}
	if len(outcome.Actions) != 2 || outcome.Actions[0].Capability != "activate" || outcome.Actions[0].Error != "" ||
		outcome.Actions[1].Capability != "fail" || outcome.Actions[1].Error != "rejected" {
		t.Errorf("actions = %+v, want activate (ok) then fail (rejected)", outcome.Actions)
	}
}

func TestEvaluateAndTriggerLogsFalseEvaluation(t *testing.T) {
	db := &fakeDB{rule: restmodels.Rule{
		ID: 3, Enabled: true,
		ConditionTree: &restmodels.ConditionTree{Condition: boolEq(7, "active", false)},
		Actions:       []restmodels.Action{{Type: restmodels.ActionTypeDevice, ID: 8, Capability: "activate"}},
	}}
	store := newStore()

	if _, err := New(db, store).EvaluateAndTrigger(3, time.Now(), restmodels.ScheduleTrigger{Type: restmodels.TriggerSchedule}); err != nil {
		t.Fatal(err)
	}
	if len(store.triggered) != 0 {
		t.Errorf("triggered %v on a false evaluation", store.triggered)
	}
	if len(db.triggerLog) != 1 {
		t.Fatalf("trigger log = %+v, want one entry", db.triggerLog)
	}
	entry := db.triggerLog[0]
	if _, ok := entry.Trigger.Value().(restmodels.ScheduleTrigger); !ok {
		t.Errorf("trigger = %#v, want a ScheduleTrigger", entry.Trigger.Value())
	}
	outcome, ok := entry.Outcome.Value().(restmodels.EvaluatedOutcome)
	if !ok || outcome.Result || outcome.Reason == "" || len(outcome.Actions) != 0 {
		t.Errorf("outcome = %#v, want a false evaluation with a reason and no actions", entry.Outcome.Value())
	}
	if len(outcome.States.Devices) != 1 || outcome.States.Devices[0].ID != 7 {
		t.Errorf("states = %+v, want device 7", outcome.States)
	}
}

func TestEvaluateAndTriggerDoesNotLogDisabledRule(t *testing.T) {
	db := &fakeDB{rule: restmodels.Rule{ID: 3, Enabled: false, ConditionTree: &restmodels.ConditionTree{Condition: boolEq(7, "active", true)}}}
	if _, err := New(db, newStore()).EvaluateAndTrigger(3, time.Now(), restmodels.RuleUpsertTrigger{Type: restmodels.TriggerRuleUpsert}); err != nil {
		t.Fatal(err)
	}
	if len(db.triggerLog) != 0 {
		t.Errorf("trigger log = %+v, want none for a disabled rule", db.triggerLog)
	}
}

func TestDryRunEvaluationIsNotLogged(t *testing.T) {
	db := &fakeDB{rule: restmodels.Rule{ID: 3, Enabled: true, ConditionTree: &restmodels.ConditionTree{Condition: boolEq(7, "active", true)}}}
	evaluator := NewConditionEvaluator(db, newStore())
	if _, err := evaluator.EvaluateConditionTree(3); err != nil {
		t.Fatal(err)
	}
	if _, err := evaluator.EvaluateConditionTreeDirect(db.rule.ConditionTree, nil); err != nil {
		t.Fatal(err)
	}
	if len(db.triggerLog) != 0 {
		t.Errorf("trigger log = %+v, want none for dry runs", db.triggerLog)
	}
}
