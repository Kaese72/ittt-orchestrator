package restmodels

import (
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/Kaese72/ittt-orchestrator/internal/devicestore"
	"github.com/danielgtaylor/huma/v2"
)

// TriggerLogEntry records one time a rule was triggered by rule-state: either
// an evaluation, or a device update postponed by a cooldown. Dry runs (the
// evaluate endpoints) are never logged.
type TriggerLogEntry struct {
	ID        int64        `json:"id" doc:"Assigned by the server."`
	RuleID    int          `json:"rule-id"`
	CreatedAt time.Time    `json:"created-at" doc:"When the entry was recorded."`
	Trigger   TriggerUnion `json:"trigger"`
	Outcome   OutcomeUnion `json:"outcome"`
}

func (TriggerLogEntry) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Description = "One time a rule was triggered: what caused it, and what came of it. Dry-run evaluations are not logged."
	return s
}

// --- Triggers: what caused rule-state to act on a rule ---

// Trigger types (TriggerUnion's "type").
const (
	TriggerRuleUpsert      = "rule-upsert"
	TriggerDeviceUpdate    = "device-update"
	TriggerCooldownExpired = "cooldown-expired"
	TriggerSchedule        = "schedule"
)

// Trigger is a member of TriggerUnion.
type Trigger interface {
	TriggerType() string
}

// RuleUpsertTrigger: the rule was created or replaced.
type RuleUpsertTrigger struct {
	Type string `json:"type" enum:"rule-upsert"`
}

// DeviceUpdateTrigger: a device referenced by one of the rule's conditions
// reported an update.
type DeviceUpdateTrigger struct {
	Type     string `json:"type" enum:"device-update"`
	DeviceID int    `json:"device-id" doc:"The device that reported the update."`
}

// CooldownExpiredTrigger: a cooldown started by a device update ran out.
type CooldownExpiredTrigger struct {
	Type     string `json:"type" enum:"cooldown-expired"`
	DeviceID int    `json:"device-id" doc:"The device whose update started the cooldown (the latest one, if several did)."`
}

// ScheduleTrigger: the rule's next-occurence was reached.
type ScheduleTrigger struct {
	Type string `json:"type" enum:"schedule"`
}

func (RuleUpsertTrigger) TriggerType() string      { return TriggerRuleUpsert }
func (DeviceUpdateTrigger) TriggerType() string    { return TriggerDeviceUpdate }
func (CooldownExpiredTrigger) TriggerType() string { return TriggerCooldownExpired }
func (ScheduleTrigger) TriggerType() string        { return TriggerSchedule }

func (RuleUpsertTrigger) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Description = "The rule was created or replaced."
	return s
}
func (DeviceUpdateTrigger) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Description = "A device in one of the rule's conditions reported an update."
	return s
}
func (CooldownExpiredTrigger) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Description = "A cooldown started by a device update ran out."
	return s
}
func (ScheduleTrigger) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Description = "The rule's next-occurence was reached."
	return s
}

// TriggerUnion is a JSON discriminated union of Trigger types, dispatching on
// the "type" field.
type TriggerUnion struct {
	value Trigger
}

func NewTriggerUnion(t Trigger) TriggerUnion { return TriggerUnion{value: t} }

// Value returns the trigger, or nil for a zero TriggerUnion.
func (u TriggerUnion) Value() Trigger { return u.value }

func (u TriggerUnion) MarshalJSON() ([]byte, error) {
	if u.value == nil {
		return []byte("null"), nil
	}
	return marshalWithType(u.value, u.value.TriggerType())
}

func (u *TriggerUnion) UnmarshalJSON(data []byte) error {
	typeName, err := probeType(data)
	if err != nil {
		return err
	}
	switch typeName {
	case TriggerRuleUpsert:
		u.value, err = decodeAs[RuleUpsertTrigger](data)
	case TriggerDeviceUpdate:
		u.value, err = decodeAs[DeviceUpdateTrigger](data)
	case TriggerCooldownExpired:
		u.value, err = decodeAs[CooldownExpiredTrigger](data)
	case TriggerSchedule:
		u.value, err = decodeAs[ScheduleTrigger](data)
	default:
		return fmt.Errorf("unknown trigger type: %q", typeName)
	}
	return err
}

func (TriggerUnion) Schema(r huma.Registry) *huma.Schema {
	return unionSchema(r, "What caused it; its type field selects the trigger type.", []unionMember{
		{TriggerRuleUpsert, reflect.TypeOf(RuleUpsertTrigger{})},
		{TriggerDeviceUpdate, reflect.TypeOf(DeviceUpdateTrigger{})},
		{TriggerCooldownExpired, reflect.TypeOf(CooldownExpiredTrigger{})},
		{TriggerSchedule, reflect.TypeOf(ScheduleTrigger{})},
	})
}

// --- Outcomes: what came of a trigger ---

// Outcome types (OutcomeUnion's "type").
const (
	OutcomeEvaluated = "evaluated"
	OutcomeCooldown  = "cooldown"
)

// Outcome is a member of OutcomeUnion.
type Outcome interface {
	OutcomeType() string
}

// EvaluatedOutcome: the condition tree was evaluated, and its actions
// triggered if it was true.
type EvaluatedOutcome struct {
	Type        string       `json:"type" enum:"evaluated"`
	EvaluatedAt time.Time    `json:"evaluated-at" doc:"The time the condition tree was evaluated at (which time conditions are checked against)."`
	Result      bool         `json:"result" doc:"Whether the condition tree was true."`
	Reason      string       `json:"reason,omitempty" doc:"Why the condition tree was false."`
	States      TriggerState `json:"states" doc:"The device states the conditions were evaluated against."`
	Actions     []ActionRun  `json:"actions,omitempty" doc:"The actions triggered because the condition tree was true, in order."`
}

// CooldownOutcome: a device update would have evaluated the rule, but a
// condition's cooldown postponed it.
type CooldownOutcome struct {
	Type          string    `json:"type" enum:"cooldown"`
	CooldownUntil time.Time `json:"cooldown-until" doc:"When the rule will be evaluated instead (logged then with a cooldown-expired trigger)."`
}

func (EvaluatedOutcome) OutcomeType() string { return OutcomeEvaluated }
func (CooldownOutcome) OutcomeType() string  { return OutcomeCooldown }

func (EvaluatedOutcome) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Description = "The condition tree was evaluated, and its actions triggered if it was true."
	return s
}
func (CooldownOutcome) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Description = "A device update would have evaluated the rule, but a condition's cooldown-seconds postponed it."
	return s
}

// OutcomeUnion is a JSON discriminated union of Outcome types, dispatching on
// the "type" field.
type OutcomeUnion struct {
	value Outcome
}

func NewOutcomeUnion(o Outcome) OutcomeUnion { return OutcomeUnion{value: o} }

// Value returns the outcome, or nil for a zero OutcomeUnion.
func (u OutcomeUnion) Value() Outcome { return u.value }

func (u OutcomeUnion) MarshalJSON() ([]byte, error) {
	if u.value == nil {
		return []byte("null"), nil
	}
	return marshalWithType(u.value, u.value.OutcomeType())
}

func (u *OutcomeUnion) UnmarshalJSON(data []byte) error {
	typeName, err := probeType(data)
	if err != nil {
		return err
	}
	switch typeName {
	case OutcomeEvaluated:
		u.value, err = decodeAs[EvaluatedOutcome](data)
	case OutcomeCooldown:
		u.value, err = decodeAs[CooldownOutcome](data)
	default:
		return fmt.Errorf("unknown outcome type: %q", typeName)
	}
	return err
}

func (OutcomeUnion) Schema(r huma.Registry) *huma.Schema {
	return unionSchema(r, "What came of it; its type field selects the outcome type.", []unionMember{
		{OutcomeEvaluated, reflect.TypeOf(EvaluatedOutcome{})},
		{OutcomeCooldown, reflect.TypeOf(CooldownOutcome{})},
	})
}

// --- Evaluation input and action results ---

// TriggerState is the input an evaluation saw.
type TriggerState struct {
	Devices []DeviceState `json:"devices" nullable:"false" doc:"Every device a condition read, with the attributes read from it."`
}

// DeviceState is what an evaluation read from one device.
type DeviceState struct {
	ID                int                     `json:"id"`
	Attributes        []devicestore.Attribute `json:"attributes,omitempty" doc:"The attributes conditions read, with their values at evaluation time."`
	MissingAttributes []string                `json:"missing-attributes,omitempty" doc:"Attributes conditions read that the device did not have."`
	Error             string                  `json:"error,omitempty" doc:"Set if the device could not be fetched from device-store."`
}

// ActionRun is an action triggered by an evaluation, and how it went.
type ActionRun struct {
	Action
	Error string `json:"error,omitempty" doc:"Set if device-store rejected the trigger or could not be reached."`
}

// TransformSchema overrides the one ActionRun would otherwise get from the
// embedded Action.
func (ActionRun) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Description = "An action a rule triggered, and whether triggering it failed."
	return s
}

// --- Discriminated union helpers ---

type unionMember struct {
	typeName string
	goType   reflect.Type
}

// unionSchema builds a oneOf schema with a "type" discriminator over members,
// like ConditionUnion.Schema.
func unionSchema(r huma.Registry, description string, members []unionMember) *huma.Schema {
	oneOf := make([]*huma.Schema, 0, len(members))
	mapping := make(map[string]string, len(members))
	for _, m := range members {
		ref := r.Schema(m.goType, true, m.goType.Name())
		if s := r.SchemaFromRef(ref.Ref); s != nil {
			s.Title = m.goType.Name()
		}
		oneOf = append(oneOf, ref)
		mapping[m.typeName] = ref.Ref
	}
	return &huma.Schema{
		Description:   description,
		OneOf:         oneOf,
		Discriminator: &huma.Discriminator{PropertyName: "type", Mapping: mapping},
	}
}

// marshalWithType marshals v with its "type" field set to typeName, whatever
// the struct's Type field holds, so a member built without it still
// marshals with the right discriminator.
func marshalWithType(v any, typeName string) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	fields["type"], _ = json.Marshal(typeName)
	return json.Marshal(fields)
}

func probeType(data []byte) (string, error) {
	var probe struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return "", err
	}
	return probe.Type, nil
}

func decodeAs[T any](data []byte) (T, error) {
	var v T
	err := json.Unmarshal(data, &v)
	return v, err
}
