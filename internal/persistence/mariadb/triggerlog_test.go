package mariadb

import (
	"reflect"
	"testing"
	"time"

	"github.com/Kaese72/huemie-lib/query"
	"github.com/Kaese72/ittt-orchestrator/internal/devicestore"
	"github.com/Kaese72/ittt-orchestrator/restmodels"
)

// Like TestRuleFilters: checks the trigger log filters' column and operator
// wiring without a database.
func TestTriggerLogFilters(t *testing.T) {
	for _, tc := range []struct {
		filter   query.Filter
		fragment string
	}{
		{query.Filter{Field: "trigger-type", Operator: "in", Value: "device-update,schedule"}, "trigger_source IN (?,?)"},
		{query.Filter{Field: "outcome-type", Operator: "in", Value: "cooldown"}, "outcome IN (?)"},
		{query.Filter{Field: "result", Operator: "bool-eq", Value: "true"}, "result = ?"},
		{query.Filter{Field: "device-id", Operator: "in", Value: "7"}, "device_id IN (?)"},
		{query.Filter{Field: "created-at", Operator: "date-gt", Value: "2026-11-28T00:00:00Z"}, "created_at > ?"},
	} {
		t.Run(tc.filter.Field+" "+tc.filter.Operator, func(t *testing.T) {
			fragments, _, err := query.Translate([]query.Filter{tc.filter}, triggerLogFilters)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(fragments) != 1 || fragments[0] != tc.fragment {
				t.Fatalf("fragments = %v, want [%s]", fragments, tc.fragment)
			}
		})
	}
	if _, _, err := query.Translate([]query.Filter{{Field: "states", Operator: "text-eq", Value: "x"}}, triggerLogFilters); err == nil {
		t.Error("expected an error filtering on states")
	}
}

// Every trigger and outcome type survives being flattened into a row and
// read back.
func TestTriggerLogRowRoundTrip(t *testing.T) {
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	active := true
	evaluatedTrue := restmodels.EvaluatedOutcome{
		Type: restmodels.OutcomeEvaluated, EvaluatedAt: at, Result: true,
		States: restmodels.TriggerState{Devices: []restmodels.DeviceState{
			{ID: 7, Attributes: []devicestore.Attribute{{Name: "active", Boolean: &active}}},
		}},
		Actions: []restmodels.ActionRun{{
			Action: restmodels.Action{ActionID: 1, Type: restmodels.ActionTypeDevice, ID: 8, Capability: "activate"},
			Error:  "rejected",
		}},
	}
	evaluatedFalse := restmodels.EvaluatedOutcome{
		Type: restmodels.OutcomeEvaluated, EvaluatedAt: at, Reason: "device 7.active is false",
		States: restmodels.TriggerState{Devices: []restmodels.DeviceState{}},
	}
	cooldown := restmodels.CooldownOutcome{Type: restmodels.OutcomeCooldown, CooldownUntil: at}

	for _, entry := range []restmodels.TriggerLogEntry{
		{Trigger: restmodels.NewTriggerUnion(restmodels.RuleUpsertTrigger{Type: restmodels.TriggerRuleUpsert}), Outcome: restmodels.NewOutcomeUnion(evaluatedTrue)},
		{Trigger: restmodels.NewTriggerUnion(restmodels.ScheduleTrigger{Type: restmodels.TriggerSchedule}), Outcome: restmodels.NewOutcomeUnion(evaluatedFalse)},
		{Trigger: restmodels.NewTriggerUnion(restmodels.DeviceUpdateTrigger{Type: restmodels.TriggerDeviceUpdate, DeviceID: 7}), Outcome: restmodels.NewOutcomeUnion(cooldown)},
		{Trigger: restmodels.NewTriggerUnion(restmodels.CooldownExpiredTrigger{Type: restmodels.TriggerCooldownExpired, DeviceID: 7}), Outcome: restmodels.NewOutcomeUnion(evaluatedTrue)},
	} {
		entry.RuleID, entry.CreatedAt = 3, at
		t.Run(entry.Trigger.Value().TriggerType()+"/"+entry.Outcome.Value().OutcomeType(), func(t *testing.T) {
			row, err := toTriggerLogRow(entry)
			if err != nil {
				t.Fatal(err)
			}
			got, err := row.toEntry()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, entry) {
				t.Errorf("round trip = %+v, want %+v", got, entry)
			}
		})
	}
}
