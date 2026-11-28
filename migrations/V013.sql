-- One row per time rule-state triggered a rule (restmodels.TriggerLogEntry):
-- every evaluation outside the dry-run evaluate endpoints, and every device
-- update postponed by a condition cooldown. Written only by rule-state, read
-- by api, pruned by rule-state after TRIGGERLOG_RETENTION_DAYS.
CREATE TABLE IF NOT EXISTS rule_trigger_log (
    id             BIGINT AUTO_INCREMENT PRIMARY KEY,
    rule_id        INT          NOT NULL,
    created_at     DATETIME(6)  NOT NULL,
    trigger_source VARCHAR(32)  NOT NULL, -- "trigger" is a reserved word
    device_id      INT          NULL,
    outcome        VARCHAR(32)  NOT NULL,
    evaluated_at   DATETIME(6)  NULL,
    result         TINYINT(1)   NULL,
    reason         TEXT         NULL,
    cooldown_until DATETIME(6)  NULL,
    states         JSON         NULL,
    actions        JSON         NULL,
    INDEX idx_rule_trigger_log_rule (rule_id, created_at),
    INDEX idx_rule_trigger_log_created (created_at),
    FOREIGN KEY (rule_id) REFERENCES rules(id) ON DELETE CASCADE
);
