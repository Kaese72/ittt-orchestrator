# (I)f (T)his (T)hen (T)that orchestrator

This orchestrator keeps track of rules aimed at automating some workflow.
A rule consists of `conditions`, organized into a `condition tree` and `actions`.

`Conditions` are effectively logical expressions consisting of nodes that can be true or false.

`Actions` are simply capability triggers of either groups or devices that triggers when the
conditions are true.

A `rule` simply describes what the state should be for the rule to trigger.
The actual evaluation happens on a dynamic scheduled,
which is set based on events happening outside the orchestrator (like devices
changing state) or any time based nodes in the `condition tree`. See "Scheduling".

## Condition tree

The `condition tree` is a logical expression tree with `conditions` representing different
states of devices or similar entities. Each `condition` in the tree consists of a single
boolean check. Each `condition` can also *optionally* link to another `condition` with an 
AND relationship and/or a `condition` with an OR relationship. Can link to none or both
relationships.

When the expression tree is represented in text, indentation represents
AND relationships while no additional indentation represents OR relationships. 

For example, a simple rule for an outdoor light which should be turned on in the morning if any of its two
lights are off at the time.

* Time in range 06:00–10:00 UTC
  * device[id=1].active == false
  * device[id=2].active == false

In the API, a rule with this `condition tree` would then have the `"condition-tree"` attribute and look something like this

```json
{
    "condition-tree": {
        "condition": {
            "type": "time-range",
            "from": "06:00:00",
            "to": "10:00:00"
        },
        "and": {
            "condition": {
                "type": "device-id-attribute-boolean-eq",
                "id": 1,
                "attribute": "active",
                "boolean": false
            },
            "or": {
                "condition": {
                    "type": "device-id-attribute-boolean-eq",
                    "id": 2,
                    "attribute": "active",
                    "boolean": false
                }
            }
        }
    }
}
```

When interacting with the API, you can not edit each `condition` individually, but need to work on the entire `condition tree` at once. There are no API endpoints for individual `conditions`.

Each `condition` has a type leading to different functionality and looks for different things. Different `condition types` are documented below

### Condition types

Determined by the `type` attribute of a `condition`. 

See [README.condition-types.md](README.condition-types.md) for details about each condition


## Scheduling

A `rule` is expected to be triggered, and one of the triggers is through *scheduling* 
where the rule triggers based on its *next occurence*. The *next occurence* is determined
when the `rule` is evaluated and the *next occurence* is then set based on 
what nodes there are in the `condition tree`, or not set at all if there is nothing
that interacts with scheduling. 

When a `rule` is evaluated there may be multiple things interacting with the *scheduling*.
In such a case the *next occurence* should be set to the closes non-null value returned
from the evaluation.

The *next occurence* is a date and time, and not just a time.

If no *next occurence* is set, the `rule` will not be triggered on a schedule.

The *next occurence* is stored in the `rule` on the `next_occurence` attribute
and should be presented to the user in the UI.

When an update is made to a `rule`, the *next occurence* should be calculated
and stored, then an event should be omitted such that the scheduler can fetch
the value from the database and refresh the timer. 

When a `rule` is evaluated, either via schedule or from an event, 
the *next occurence* should be updated as well.

The stored *next occurence* is always when the `rule` will next be evaluated,
whatever caused it: a time condition, a condition cooldown postponing an
evaluation (see `cooldown-seconds`), or a rule update. After a restart the
scheduler restores every pending evaluation from it.

## Backoff

A `rule` can optionally be configured with a `backoff-duration-seconds` value. When set, it prevents
actions from firing immediately when conditions first become true. Instead the rule schedules itself
to re-evaluate after that many seconds. Actions only fire once the backoff window has elapsed **and**
conditions are still true at re-evaluation time.

If conditions become false while a backoff is in progress the countdown is cancelled, so actions
will never fire from a backoff that has already become stale.

The current backoff deadline is exposed read-only as `backoff-until` on the rule and reflects the
time at which the next re-evaluation is scheduled.

Updating a rule clears any in-progress backoff so the countdown restarts on the next evaluation.

## Actions

Each `rule` when triggered will result in a set of `actions` triggering.
An `action` is simply a capability with arguments that will be used when the 
`rule` triggers. The capabilities can be for either `groups` or `devices`. 

In the API, for a `rule`, it looks something like

```json
{
    "actions": [
        {
            "type": "device-capability",
            "id": 1,
            "capability": "activate",
            "args": {}
        }
    ]
}
```

There are no API endpoints for individual `actions`. Like the `condition tree`,
the full list of `actions` is sent as part of the `rule` when creating it
(`POST /rules`) or replacing it (`PUT /rules/{id}`), and the stored actions are
replaced with the supplied list. `action-id` is assigned by the server, ignored
on input and not stable across updates.

An action's `type` is either `device-capability` (`id` is a device ID) or
`group-capability` (`id` is a group ID); any other value is rejected.

## Trigger log

Every time `rule-state` triggers a rule, it writes an entry to the rule's trigger log
(`rule_trigger_log`, see `migrations/V013.sql`). Dry runs (`GET /rules/{id}/evaluate` and
`POST /evaluate`) are never logged, and neither is a disabled rule, since it is not evaluated.

Besides `id`, `rule-id` and `created-at`, an entry has two typed objects, each a
discriminated union on its `type` field (a `oneOf` in the OpenAPI spec, like a condition):

`trigger`, what caused it:

| `type` | Meaning | Fields |
|---|---|---|
| `rule-upsert` | The rule was created or replaced | |
| `device-update` | A device in one of its conditions reported an update | `device-id` |
| `cooldown-expired` | A cooldown started by a device update ran out | `device-id` (of that update) |
| `schedule` | Its *next occurence* was reached | |

`outcome`, what came of it:

| `type` | Meaning | Fields |
|---|---|---|
| `evaluated` | The condition tree was evaluated, and its actions triggered if it was true | `evaluated-at` (the time conditions are checked against), `result`, `reason` (when false), `states`, `actions` (each with an `error` if device-store rejected it or could not be reached) |
| `cooldown` | A device update would have evaluated the rule, but a condition's `cooldown-seconds` postponed it. That evaluation is logged too, with a `cooldown-expired` trigger | `cooldown-until` |

```json
{
    "id": 1041, "rule-id": 3, "created-at": "2026-11-28T18:01:41.3Z",
    "trigger": {"type": "device-update", "device-id": 7},
    "outcome": {"type": "cooldown", "cooldown-until": "2026-11-28T18:02:11.3Z"}
}
```

In the database an entry is one flat row, with a column for every field of every type (NULL
where the entry's types don't have it), so it can be filtered on; persistence converts between
the two.

`states` is stored as a JSON blob. It lists every device a condition read, with only the
attributes conditions read and their values at evaluation time. Attributes the device did not
have are listed in `missing-attributes`, and a device that could not be fetched has an `error`:

```json
{
    "devices": [
        {"id": 7, "attributes": [{"name": "active", "boolean-state": true}]},
        {"id": 9, "error": "device-store returned 404: ..."}
    ]
}
```

`GET /ittt-orchestrator/v0/rules/{id}/trigger-log` returns a page of a rule's entries, newest
first (`offset`/`limit`, total in `X-Total-Count`, view access to automation rules required).
`filters` takes the same shape as for rules:

| Field | Operators |
|---|---|
| `trigger-type`, `outcome-type` | `in` (comma-separated types) |
| `device-id` | `in` (comma-separated IDs; the trigger's `device-id`) |
| `result` | `bool-eq` (`"true"`/`"false"`) |
| `created-at` | `date-eq`, `date-lt`, `date-gt` (RFC3339 timestamp) |

Entries are deleted with their rule. `rule-state` also deletes entries older than
`TRIGGERLOG_RETENTION_DAYS` (default 30, `0` keeps them forever), at startup and then hourly.
A rule on a device that reports often gets an entry for every report, so that is what keeps
the table from growing without bound.

Writing an entry never stops a rule from working: if it fails, the error is logged and the
rule carries on.

## Filtering rules

`GET /ittt-orchestrator/v0/rules` takes `filters`, a JSON array of `{field, operator, value}`:

| Field | Operators |
|---|---|
| `name` | `text-eq`, `text-contains` |
| `enabled` | `bool-eq` (`"true"`/`"false"`) |
| `related-devices`, `related-groups` | `in` (comma-separated IDs; see below) |
| `next-occurence` | `date-eq`, `date-lt`, `date-gt` (RFC3339 timestamp); `is-null` (`"true"`: not scheduled, `"false"`: scheduled) |

The rule-state mode uses the same filters internally: enabled rules involving a device on
each device update, and enabled, scheduled rules (only their ID and `next-occurence`) at
startup.

## Related devices and groups

Every rule carries two read-only lists, derived from its condition tree and actions and
stored whenever the rule is saved:

* `related-devices`: every device the rule refers to, in a condition or as the target of a
  `device-capability` action.
* `related-groups`: every group that is the target of a `group-capability` action.

Both are sorted ID lists, always present in responses (empty when there are none) and
ignored on input. A group's member devices are *not* in `related-devices`: membership lives
in device-store and changes without the rule being saved.

They can be filtered with the `in` operator and a comma-separated list of IDs, matching
rules that refer to any of them, e.g. every rule involving device 7:

```
GET /ittt-orchestrator/v0/rules?filters=[{"field":"related-devices","operator":"in","value":"7"}]
```

They are stored on the rule itself, as JSON arrays in the `related_devices` / `related_groups`
columns of `rules` (see `migrations/V012.sql`, which also backfills existing rules), rewritten in
the same transaction that saves the rule, and filtered with `JSON_OVERLAPS`. That can't use an
index, so the filter scans every rule; fine for the number of rules a home has.

## Rule schema

`GET /ittt-orchestrator/v0/rules/schema` returns the JSON Schema of a rule as one
self-contained document: `Rule` at the top level, and the condition tree, every condition
type and actions under `$defs`. It is meant for clients that write rules without reading
the whole OpenAPI spec, such as the chatbot and its MCP clients (AI agents). It requires
view access to automation rules.

It is not maintained separately: it is the same schema the OpenAPI spec publishes,
generated by huma from `restmodels`, bundled once at startup (`restwebapp.BundleSchema`).
That includes the behavior descriptions: `doc` tags on fields, and each type's
`TransformSchema` (see `restmodels/condition_schema.go` and `restmodels/rule.go`), which
say what each condition checks, how `and`/`or` combine and when a rule fires. A new
condition type therefore needs its description there too;
`TestConditionSchemasDescribed` fails without one.

# Implementation details

## Service interactions

* Capabilities are triggered via the `device-store`
* When devices are updates, the updates are received via rabbitmq from the `device-store`
* Current state of devices are fetched from the `device-store` API and not stored locally.

## Database

### Database schema overview

* Rule -> condition
  * Links to the "root" of the `condition tree`
* Condition -> Rule
  * What `rule` does the `condition` belong to
* Condition -> Condition
  * Not a foreign key, only used for `condition tree` reconstruction.
* Action -> Rule
  * What `rule` does the action belong to

### Database migrations

The database authentication is expected to be setup ahead of time.
The username and password is supplied to the service for authentication towards
the database.

Migrations are handled by flyway in a separate container that is expected to run **before**
a new version of the service is setup. The new version of the database is expected
to be backwards compatible.