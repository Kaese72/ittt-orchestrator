package restmodels

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestTriggerLogEntryJSON(t *testing.T) {
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	entry := TriggerLogEntry{
		ID: 1, RuleID: 3, CreatedAt: at,
		// Type left unset on purpose: the union fills in the discriminator.
		Trigger: NewTriggerUnion(DeviceUpdateTrigger{DeviceID: 7}),
		Outcome: NewOutcomeUnion(CooldownOutcome{CooldownUntil: at}),
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":1,"rule-id":3,"created-at":"2026-11-28T12:00:00Z",` +
		`"trigger":{"device-id":7,"type":"device-update"},` +
		`"outcome":{"cooldown-until":"2026-11-28T12:00:00Z","type":"cooldown"}}`
	if string(raw) != want {
		t.Fatalf("marshalled\n %s\nwant\n %s", raw, want)
	}

	var got TriggerLogEntry
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	wantBack := entry
	wantBack.Trigger = NewTriggerUnion(DeviceUpdateTrigger{Type: TriggerDeviceUpdate, DeviceID: 7})
	wantBack.Outcome = NewOutcomeUnion(CooldownOutcome{Type: OutcomeCooldown, CooldownUntil: at})
	if !reflect.DeepEqual(got, wantBack) {
		t.Errorf("unmarshalled %+v, want %+v", got, wantBack)
	}
}

func TestTriggerAndOutcomeUnknownType(t *testing.T) {
	var trigger TriggerUnion
	if err := json.Unmarshal([]byte(`{"type":"nope"}`), &trigger); err == nil {
		t.Error("expected an error for an unknown trigger type")
	}
	var outcome OutcomeUnion
	if err := json.Unmarshal([]byte(`{"type":"nope"}`), &outcome); err == nil {
		t.Error("expected an error for an unknown outcome type")
	}
}
