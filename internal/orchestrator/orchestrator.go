package orchestrator

import (
	"fmt"
	"sort"
	"time"

	log "github.com/Kaese72/huemie-lib/logging"
	"github.com/Kaese72/ittt-orchestrator/internal/devicestore"
	"github.com/Kaese72/ittt-orchestrator/internal/persistence"
	"github.com/Kaese72/ittt-orchestrator/restmodels"
)

// DeviceStateReader is the read-only view of device-store used for condition evaluation.
// This is all the api mode ever needs from device-store.
type DeviceStateReader interface {
	GetDevice(id int) (devicestore.Device, error)
}

// DeviceStoreClient is the full device-store interface used by rule-state: condition
// evaluation plus capability triggering.
type DeviceStoreClient interface {
	DeviceStateReader
	TriggerDeviceCapability(id int, capability string, args map[string]any) error
	TriggerGroupCapability(id int, capability string, args map[string]any) error
}

// ConditionEvaluator performs read-only rule condition evaluation. It is the only
// orchestrator type used by the api mode.
type ConditionEvaluator struct {
	db       persistence.PersistenceDB
	dsClient DeviceStateReader
}

func NewConditionEvaluator(db persistence.PersistenceDB, dsClient DeviceStateReader) *ConditionEvaluator {
	return &ConditionEvaluator{db: db, dsClient: dsClient}
}

// EvaluateConditionTree evaluates the condition tree of the given rule against the
// current time and live device state, returning the result without triggering any actions.
func (e *ConditionEvaluator) EvaluateConditionTree(ruleID int) (restmodels.EvalResult, error) {
	rule, err := e.db.GetRule(ruleID)
	if err != nil {
		return restmodels.EvalResult{}, err
	}
	if rule.ConditionTree == nil {
		return restmodels.EvalResult{}, fmt.Errorf("rule %d has no condition tree", ruleID)
	}
	return rule.ConditionTree.Evaluate(newEvalContext(e.dsClient, time.Now())), nil
}

// EvaluateConditionTreeDirect evaluates the given condition tree at the given time (or now
// if at is nil), without looking up any rule from the database.
func (e *ConditionEvaluator) EvaluateConditionTreeDirect(tree *restmodels.ConditionTree, at *time.Time) (restmodels.EvalResult, error) {
	now := time.Now()
	if at != nil {
		now = *at
	}
	return tree.Evaluate(newEvalContext(e.dsClient, now)), nil
}

// Orchestrator evaluates rules and triggers actions. It is only used by rule-state mode.
type Orchestrator struct {
	db       persistence.PersistenceDB
	dsClient DeviceStoreClient
}

func New(db persistence.PersistenceDB, dsClient DeviceStoreClient) *Orchestrator {
	return &Orchestrator{db: db, dsClient: dsClient}
}

// EvaluateAndTrigger evaluates the condition tree of the given rule at evalTime,
// triggers actions if conditions are true, records the evaluation in the
// trigger log as caused by trigger, and returns the EvalResult so the caller can act on
// NextOccurrence. A disabled rule is neither evaluated nor logged.
func (o *Orchestrator) EvaluateAndTrigger(ruleID int, evalTime time.Time, trigger restmodels.Trigger) (restmodels.EvalResult, error) {
	rule, err := o.db.GetRule(ruleID)
	if err != nil {
		return restmodels.EvalResult{}, err
	}
	if !rule.Enabled {
		return restmodels.EvalResult{}, nil
	}
	if rule.ConditionTree == nil {
		return restmodels.EvalResult{}, fmt.Errorf("rule %d has no condition tree", ruleID)
	}

	// Clear an expired cooldown so the UI does not show stale data.
	if rule.CooldownUntil != nil && evalTime.After(*rule.CooldownUntil) {
		if err := o.db.UpdateCooldownUntil(ruleID, nil); err != nil {
			return restmodels.EvalResult{}, err
		}
	}

	ctx := newEvalContext(o.dsClient, evalTime)
	result := rule.ConditionTree.Evaluate(ctx)

	var runs []restmodels.ActionRun
	if result.Result {
		for _, action := range rule.Actions {
			run := restmodels.ActionRun{Action: action}
			if err := triggerAction(o.dsClient, action); err != nil {
				log.Error(fmt.Sprintf("failed to trigger action %d for rule %d: %s", action.ActionID, ruleID, err.Error()), map[string]interface{}{})
				run.Error = err.Error()
			}
			runs = append(runs, run)
		}
	}

	WriteTriggerLog(o.db, restmodels.TriggerLogEntry{
		RuleID:  ruleID,
		Trigger: restmodels.NewTriggerUnion(trigger),
		Outcome: restmodels.NewOutcomeUnion(restmodels.EvaluatedOutcome{
			Type:        restmodels.OutcomeEvaluated,
			EvaluatedAt: evalTime,
			Result:      result.Result,
			Reason:      result.Reason,
			States:      ctx.state(),
			Actions:     runs,
		}),
	})

	return result, nil
}

// WriteTriggerLog stamps entry with the current time and stores it in the
// trigger log. A failure is logged, not returned: the trigger log is an audit
// trail, and failing to write it must not stop rules from working.
func WriteTriggerLog(db persistence.PersistenceDB, entry restmodels.TriggerLogEntry) {
	entry.CreatedAt = time.Now()
	if err := db.InsertTriggerLogEntry(entry); err != nil {
		log.Error(fmt.Sprintf("failed to write trigger log entry for rule %d: %s", entry.RuleID, err.Error()), map[string]interface{}{})
	}
}

// evalContext carries per-evaluation state: a device-store reader, a cache of
// already-fetched device attributes, and the logical evaluation time. It also
// records what the conditions read (see state), for the trigger log.
type evalContext struct {
	dsClient    DeviceStateReader
	deviceCache map[int][]devicestore.Attribute
	now         time.Time
	// deviceErrors holds the fetch error of each device that could not be
	// fetched; read holds, per device, the attribute names conditions asked
	// for, in the order first asked.
	deviceErrors map[int]string
	read         map[int][]string
}

func newEvalContext(dsClient DeviceStateReader, now time.Time) *evalContext {
	return &evalContext{
		dsClient:     dsClient,
		deviceCache:  make(map[int][]devicestore.Attribute),
		now:          now,
		deviceErrors: make(map[int]string),
		read:         make(map[int][]string),
	}
}

func (c *evalContext) Now() time.Time {
	return c.now
}

func (c *evalContext) GetDeviceAttribute(deviceID int, attribute string) (*devicestore.Attribute, error) {
	c.recordRead(deviceID, attribute)
	if _, ok := c.deviceCache[deviceID]; !ok {
		device, err := c.dsClient.GetDevice(deviceID)
		if err != nil {
			c.deviceErrors[deviceID] = err.Error()
			return nil, err
		}
		delete(c.deviceErrors, deviceID)
		c.deviceCache[deviceID] = device.Attributes // devicestore.Device is a value type
	}
	for _, attr := range c.deviceCache[deviceID] {
		if attr.Name == attribute {
			return &attr, nil
		}
	}
	return nil, nil
}

func (c *evalContext) recordRead(deviceID int, attribute string) {
	for _, name := range c.read[deviceID] {
		if name == attribute {
			return
		}
	}
	c.read[deviceID] = append(c.read[deviceID], attribute)
}

// state returns the device states the evaluation read: for each device a
// condition asked about (sorted by ID), the attributes asked for with their
// values, the ones the device lacked, or why it could not be fetched.
func (c *evalContext) state() restmodels.TriggerState {
	ids := make([]int, 0, len(c.read))
	for id := range c.read {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	state := restmodels.TriggerState{Devices: []restmodels.DeviceState{}}
	for _, id := range ids {
		device := restmodels.DeviceState{ID: id}
		if errText, failed := c.deviceErrors[id]; failed {
			device.Error = errText
			state.Devices = append(state.Devices, device)
			continue
		}
		for _, name := range c.read[id] {
			found := false
			for _, attr := range c.deviceCache[id] {
				if attr.Name == name {
					device.Attributes = append(device.Attributes, attr)
					found = true
					break
				}
			}
			if !found {
				device.MissingAttributes = append(device.MissingAttributes, name)
			}
		}
		state.Devices = append(state.Devices, device)
	}
	return state
}

func triggerAction(dsClient DeviceStoreClient, action restmodels.Action) error {
	switch action.Type {
	case restmodels.ActionTypeDevice:
		return dsClient.TriggerDeviceCapability(action.ID, action.Capability, action.Args)
	case restmodels.ActionTypeGroup:
		return dsClient.TriggerGroupCapability(action.ID, action.Capability, action.Args)
	default:
		return fmt.Errorf("unknown action type: %s", action.Type)
	}
}
