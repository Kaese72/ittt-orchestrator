package mariadb

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	libquery "github.com/Kaese72/huemie-lib/query"
	"github.com/Kaese72/ittt-orchestrator/restmodels"
)

// Trigger log entries are stored flat, one column per field of any trigger
// or outcome type (NULL where the entry's types have no such field), so they
// can be filtered on; triggerLogRow converts between the two.

// triggerLogFilters defines what filters are available for trigger log entries.
var triggerLogFilters = map[string]libquery.FieldSpec{
	"trigger-type": libquery.Merge(libquery.InOperator("trigger_source")),
	"outcome-type": libquery.Merge(libquery.InOperator("outcome")),
	"device-id":    libquery.Merge(libquery.InOperator("device_id")),
	"result":       libquery.Merge(libquery.BoolOperator("result")),
	"created-at":   libquery.Merge(libquery.DateOperators("created_at")),
}

// triggerLogRow is one rule_trigger_log row.
type triggerLogRow struct {
	ID            int64
	RuleID        int
	CreatedAt     time.Time
	TriggerSource string
	DeviceID      sql.NullInt64
	Outcome       string
	EvaluatedAt   sql.NullTime
	Result        sql.NullBool
	Reason        sql.NullString
	CooldownUntil sql.NullTime
	States        []byte
	Actions       []byte
}

func toTriggerLogRow(entry restmodels.TriggerLogEntry) (triggerLogRow, error) {
	row := triggerLogRow{RuleID: entry.RuleID, CreatedAt: entry.CreatedAt.UTC()}

	switch trigger := entry.Trigger.Value().(type) {
	case restmodels.RuleUpsertTrigger, restmodels.ScheduleTrigger:
	case restmodels.DeviceUpdateTrigger:
		row.DeviceID = sql.NullInt64{Int64: int64(trigger.DeviceID), Valid: true}
	case restmodels.CooldownExpiredTrigger:
		row.DeviceID = sql.NullInt64{Int64: int64(trigger.DeviceID), Valid: true}
	default:
		return row, fmt.Errorf("unsupported trigger %T", trigger)
	}
	row.TriggerSource = entry.Trigger.Value().TriggerType()

	switch outcome := entry.Outcome.Value().(type) {
	case restmodels.EvaluatedOutcome:
		row.EvaluatedAt = sql.NullTime{Time: outcome.EvaluatedAt.UTC(), Valid: true}
		row.Result = sql.NullBool{Bool: outcome.Result, Valid: true}
		row.Reason = sql.NullString{String: outcome.Reason, Valid: outcome.Reason != ""}
		states, err := json.Marshal(outcome.States)
		if err != nil {
			return row, err
		}
		row.States = states
		if len(outcome.Actions) > 0 {
			if row.Actions, err = json.Marshal(outcome.Actions); err != nil {
				return row, err
			}
		}
	case restmodels.CooldownOutcome:
		row.CooldownUntil = sql.NullTime{Time: outcome.CooldownUntil.UTC(), Valid: true}
	default:
		return row, fmt.Errorf("unsupported outcome %T", outcome)
	}
	row.Outcome = entry.Outcome.Value().OutcomeType()
	return row, nil
}

func (row triggerLogRow) toEntry() (restmodels.TriggerLogEntry, error) {
	entry := restmodels.TriggerLogEntry{ID: row.ID, RuleID: row.RuleID, CreatedAt: row.CreatedAt}
	deviceID := int(row.DeviceID.Int64)

	switch row.TriggerSource {
	case restmodels.TriggerRuleUpsert:
		entry.Trigger = restmodels.NewTriggerUnion(restmodels.RuleUpsertTrigger{Type: row.TriggerSource})
	case restmodels.TriggerSchedule:
		entry.Trigger = restmodels.NewTriggerUnion(restmodels.ScheduleTrigger{Type: row.TriggerSource})
	case restmodels.TriggerDeviceUpdate:
		entry.Trigger = restmodels.NewTriggerUnion(restmodels.DeviceUpdateTrigger{Type: row.TriggerSource, DeviceID: deviceID})
	case restmodels.TriggerCooldownExpired:
		entry.Trigger = restmodels.NewTriggerUnion(restmodels.CooldownExpiredTrigger{Type: row.TriggerSource, DeviceID: deviceID})
	default:
		return entry, fmt.Errorf("trigger log entry %d: unknown trigger %q", row.ID, row.TriggerSource)
	}

	switch row.Outcome {
	case restmodels.OutcomeEvaluated:
		outcome := restmodels.EvaluatedOutcome{
			Type:        row.Outcome,
			EvaluatedAt: row.EvaluatedAt.Time,
			Result:      row.Result.Bool,
			Reason:      row.Reason.String,
			States:      restmodels.TriggerState{Devices: []restmodels.DeviceState{}},
		}
		if len(row.States) > 0 {
			if err := json.Unmarshal(row.States, &outcome.States); err != nil {
				return entry, fmt.Errorf("trigger log entry %d states: %w", row.ID, err)
			}
		}
		if len(row.Actions) > 0 {
			if err := json.Unmarshal(row.Actions, &outcome.Actions); err != nil {
				return entry, fmt.Errorf("trigger log entry %d actions: %w", row.ID, err)
			}
		}
		entry.Outcome = restmodels.NewOutcomeUnion(outcome)
	case restmodels.OutcomeCooldown:
		entry.Outcome = restmodels.NewOutcomeUnion(restmodels.CooldownOutcome{Type: row.Outcome, CooldownUntil: row.CooldownUntil.Time})
	default:
		return entry, fmt.Errorf("trigger log entry %d: unknown outcome %q", row.ID, row.Outcome)
	}
	return entry, nil
}

func (p *mariadbPersistence) InsertTriggerLogEntry(entry restmodels.TriggerLogEntry) error {
	row, err := toTriggerLogRow(entry)
	if err != nil {
		return err
	}
	_, err = p.db.Exec(`
		INSERT INTO rule_trigger_log
			(rule_id, created_at, trigger_source, device_id, outcome, evaluated_at, result, reason, cooldown_until, states, actions)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, row.RuleID, row.CreatedAt, row.TriggerSource, row.DeviceID, row.Outcome,
		row.EvaluatedAt, row.Result, row.Reason, row.CooldownUntil, nilIfEmpty(row.States), nilIfEmpty(row.Actions))
	return err
}

func (p *mariadbPersistence) GetTriggerLog(ruleID int, filters []libquery.Filter, pagination libquery.Pagination) ([]restmodels.TriggerLogEntry, int, error) {
	fragments, args, err := libquery.Translate(filters, triggerLogFilters)
	if err != nil {
		return nil, 0, err
	}
	fragments = append([]string{"rule_id = ?"}, fragments...)
	args = append([]any{ruleID}, args...)
	whereClause := strings.Join(fragments, " AND ")
	total, err := countRows(p.db, "rule_trigger_log", whereClause, args)
	if err != nil {
		return nil, 0, err
	}
	limitClause, limitArgs := paginationClause(pagination)
	rows, err := p.db.Query(`
		SELECT id, rule_id, created_at, trigger_source, device_id, outcome, evaluated_at, result, reason, cooldown_until, states, actions
		FROM rule_trigger_log WHERE `+whereClause+` ORDER BY created_at DESC, id DESC`+limitClause,
		append(args, limitArgs...)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	entries := []restmodels.TriggerLogEntry{}
	for rows.Next() {
		var row triggerLogRow
		if err := rows.Scan(&row.ID, &row.RuleID, &row.CreatedAt, &row.TriggerSource, &row.DeviceID, &row.Outcome,
			&row.EvaluatedAt, &row.Result, &row.Reason, &row.CooldownUntil, &row.States, &row.Actions); err != nil {
			return nil, 0, err
		}
		entry, err := row.toEntry()
		if err != nil {
			return nil, 0, err
		}
		entries = append(entries, entry)
	}
	return entries, total, rows.Err()
}

func (p *mariadbPersistence) PruneTriggerLog(olderThan time.Time) (int64, error) {
	result, err := p.db.Exec(`DELETE FROM rule_trigger_log WHERE created_at < ?`, olderThan.UTC())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// nilIfEmpty stores an empty JSON blob as NULL.
func nilIfEmpty(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	return raw
}
