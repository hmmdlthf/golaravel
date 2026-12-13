# Request Queue (AI support chatbot, slice 2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Turn the bug reports and feature requests the support chat records into a queue with boundaries, an approval ladder, duplicate merging, GitHub issues for the developer, chat notices for requesters, and pricing that is off by default.

**Architecture:** A new package `pkg/requests` listens to `pkg/support` events and keeps its own store (memory and SQL). Every state change is one transaction that also writes outbox jobs; a worker runs the jobs (duplicate check, chat notice, GitHub calls) with retries. GitHub sits behind a `Tracker` interface with one driver in `pkg/requests/github`. `pkg/support` gets six small, non-breaking additions.

**Tech Stack:** Go (toolchain at `/home/steadyahmad/sdk/go/bin`), `database/sql` with `pkg/database.Dialect`, `pkg/http` client, `pkg/ai`, templ, plain JavaScript and CSS.

**Spec:** `docs/superpowers/specs/2026-12-13-request-queue-design.md` (parent: `docs/superpowers/specs/2026-12-13-ai-support-chatbot-design.md`, Part 1).

## Global Constraints

- Every shell command starts with `export PATH=/home/steadyahmad/sdk/go/bin:$PATH`.
- Module path `github.com/golaravel/golaravel`. No new dependencies: `go.mod` and `go.sum` do not change.
- In `pkg/support`, no exported name is removed or changes signature, and the `Store` interface is untouched. With no boundaries hook set, the chat behaves exactly as in v1.39.0.
- Runs on SQLite, MySQL and PostgreSQL. SQL goes through `database.Dialect` (`Rebind`, `KeyType`, `InsertIgnore`, `Upsert`); table names take an optional prefix checked with `database.ValidIdentifier`.
- Nothing sent to a tracker or to the AI provider for the duplicate check may contain a tenant ID or name, a user key or name, a requester's original words, or a recording. Only `Summary`, `Details`, kind, level, app name and version, and the count.
- Tokens and secrets never appear in an error, an event, a log line or an HTTP response.
- An item a person may not open answers the same 404 body as an unknown ID.
- Side effects (chat notices, tracker calls, AI calls) happen only in the worker, never in an HTTP handler or an event listener.
- States, exact strings: `pending`, `with_developer`, `accepted`, `quoted`, `agreed`, `done`, `rejected`, `merged`. Intake status for refusals: `refused`. Default accepted label: `accepted`. Agreed label: `agreed`.
- Chat notices exist in `en`, `si`, `ta`, `ar`, `es`, `de`, with English as fallback, chosen by the ticket's language.
- Before each commit: `gofmt -l pkg integration` prints nothing, `go vet ./pkg/requests/... ./pkg/support/...` is clean, and `go test -race ./pkg/requests/... ./pkg/support/...` passes.
- Commits end with `Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>`. Work stays on branch `feat/request-queue`; nothing is pushed.
- `*_templ.go` files are generated with the templ version named in `go.mod`, never edited by hand.

## Review Focus

1. **Text that steers GitHub.** A summary containing `@someone`, `#12`, or `<!-- golaravel-request:... -->` must not mention a user, link an issue, or forge a marker. Test in Task 9.
2. **An approver with an empty stage.** `Approver{Stage: ""}` who is not the developer must see and act on nothing, even though developer-stage items have an empty stage. Test in Task 6.
3. **A ladder hook that returns junk.** Stages with an empty name, the name `developer`, or a repeat are dropped before the item is created. Test in Task 6.
4. **A notice for a ticket that is gone.** `support.ErrTicketNotFound` finishes the job instead of retrying forever. Test in Task 7.
5. **`/quote` text people actually type.** `/quote 500`, `/quote 12.50`, `/quote 0`, `/quote free`, `/quote -5`, `/quote abc`, `/quote 99999999999999`, and `/quote 500` inside a longer comment. Test in Task 10.

---

## File map

`pkg/support` (modify): `intake.go`, `sql.go`, `service.go`, `turn.go`, `events.go`, and their tests.

`pkg/requests` (create):

| File | Holds |
|---|---|
| `requests.go` | types, states, errors, IDs |
| `machine.go` | allowed moves |
| `store.go` | `Store`, `Tx`, filters |
| `memory.go`, `sql.go` | the two stores |
| `requeststest/contract.go` | shared store contract test |
| `queue.go` | `Config`, `New`, `Attach`, intake ingestion, boundaries |
| `approve.go` | access rules, approve, reject, views |
| `worker.go` | outbox worker, job handlers table |
| `notices.go` | requester notices in six languages |
| `dedupe.go` | duplicate check and merging |
| `tracker.go` | `Tracker`, `Issue`, `Resolve`, issue text, `FakeTracker`, `Sync` |
| `developer.go` | developer actions without a tracker |
| `pricing.go` | quote walk |
| `events.go` | events |
| `http.go` | `Mount` and handlers |
| `page.templ`, `page_templ.go`, `page.js`, `page.css` | the requests page |
| `github/github.go`, `github/webhook.go` | the GitHub driver |

`integration/requests_test.go`, `docs/requests.md`, `docs/support-chat.md`, `CHANGELOG.md`.

---

### Task 1: Intake fields and the SQL upgrade (`pkg/support`)

**Files:** Modify `pkg/support/intake.go`, `pkg/support/sql.go`, `pkg/support/turn.go`; tests `pkg/support/intake_test.go`, `pkg/support/sql_test.go`, `pkg/support/turn_test.go` (use the existing test files that cover these).

**Interfaces — Produces:**
- `Intake.Reason string`, `Intake.RecordingID string`
- `const IntakeStatusRefused = "refused"`
- `IntakeFilter.Since time.Time` (zero = no lower bound; otherwise `CreatedAt >= Since`)

- [ ] **Step 1: Failing tests**
  - `TestListIntakesSince` (memory and SQL): three intakes at t, t+1h, t+2h; `Since: t+1h` returns the last two, oldest first.
  - `TestIntakeRoundTripsReasonAndRecording` (memory and SQL): `Reason: "core change"`, `RecordingID: "REC-1"` come back unchanged.
  - `TestMigrateUpgradesV1390Intakes` (SQLite): create `support_intakes` with the v1.39.0 column list (copy the `CREATE TABLE` from `git show v1.39.0:pkg/support/sql.go`), insert one row, run `Migrate` twice; both succeed, the old row lists with `Reason == ""` and `RecordingID == ""`, and a new intake with both fields round-trips.
  - `TestVoiceIntakeCarriesRecordingID`: a voice message whose turn calls `report_bug` (use `ai.NewFake`) stores an intake whose `RecordingID` equals the user message's `RecordingID`; a typed message stores `""`.
- [ ] **Step 2:** Run `go test ./pkg/support/ -run 'Since|RoundTripsReason|UpgradesV1390|CarriesRecordingID'`; expect compile failures.
- [ ] **Step 3: Implement.** Columns `reason` (the store's text type) and `recording_id` (`KeyType`), both `NOT NULL DEFAULT ''`. `Migrate` adds each column when a `SELECT <col> FROM <intakes> WHERE 1=0` fails. In `runTurn`, the turn's recording is the `RecordingID` of the last stored message with `SenderType == "user"`; `toolRun` carries it to `newIntake`. No function signature changes.
- [ ] **Step 4:** Run the tests; expect PASS. Run the whole `pkg/support` suite with `-race`.
- [ ] **Step 5: Commit** `feat(support): intake reason, recording and since filter, with SQL upgrade`.

### Task 2: Boundaries hook, `refuse_request`, `PostNotice` (`pkg/support`)

**Files:** Modify `pkg/support/service.go`, `turn.go`, `events.go`; tests in `turn_test.go`, `service_test.go`.

**Interfaces — Consumes:** Task 1. **Produces:**
- `func (s *Service) SetBoundaries(fn func(ctx context.Context, t *Ticket) string)`
- `type IntakeRefusedEvent struct { Ticket *Ticket; Intake *Intake; Timestamp time.Time }` (JSON tags like its neighbours)
- `func (s *Service) PostNotice(ctx context.Context, ticketID, text, key string) (*SupportMessage, error)`
- AI tool `refuse_request` with required string arguments `summary` and `reason`.

- [ ] **Step 1: Failing tests**
  - `TestNoBoundariesMeansV1390Tools`: with no hook, and with a hook returning `""`, the request recorded by `ai.NewFake` has exactly the four v1.39.0 tool names and a system prompt equal to the one produced before this change (compare against a turn on a service that never had the hook set).
  - `TestBoundariesAddRulesAndTool`: hook returns `"Refuse: changes to billing."`; the system prompt contains that text and the tools include `refuse_request`.
  - `TestRefuseRequestRecordsRefusal`: the fake calls `refuse_request{summary:"Rewrite billing", reason:"Changes to billing are refused."}`; one intake exists with `Kind == IntakeFeature`, `Status == IntakeStatusRefused`, `Reason` as given, `Original` the user's message; exactly one `IntakeRefusedEvent` and zero `IntakeRecordedEvent` were dispatched; the tool result text tells the model the refusal was logged.
  - `TestRefuseRequestWithoutBoundariesIsUnknownTool`: with no hook, a `refuse_request` call changes nothing and returns an error result.
  - `TestPostNotice`: stores a message with `SenderType == "system"`, `OriginalLanguage` the ticket's language, fires one `MessageAddedEvent`; a second call with the same non-empty `key` returns the first message and stores nothing; `key == ""` always stores; unknown ticket returns an error wrapping `ErrTicketNotFound`; the ticket's `Mode` and `Status` are unchanged.
  - `TestPostNoticeWaitsForTheTicketLock`: while a turn holds the ticket (a fake provider blocked on a channel), `PostNotice` returns only after the turn ends.
- [ ] **Step 2:** Run; expect failures.
- [ ] **Step 3: Implement.** The tool list is built per turn: `turnTools` plus `refuse_request` when the hook returned text. The rules are appended to the system prompt under a heading `Request rules:` followed by one fixed sentence telling the assistant to refuse in the chat, give the matching rule as the reason, call `refuse_request`, and never invent a rule. `PostNotice` takes the ticket lock; with a key, the message ID is `MSG-` plus the first 32 hex characters of SHA-256 of the key, and an existing message with that ID on the ticket is returned as is.
- [ ] **Step 4:** Run; expect PASS; whole package with `-race`.
- [ ] **Step 5: Commit** `feat(support): boundaries hook, refuse_request tool and PostNotice`.

### Task 3: Types and the state machine (`pkg/requests`)

**Files:** Create `pkg/requests/requests.go`, `machine.go`, `events.go`, `machine_test.go`.

**Interfaces — Produces** (exact):

```go
type State string // StatePending, StateWithDeveloper, StateAccepted, StateQuoted,
                  // StateAgreed, StateDone, StateRejected, StateMerged
type Stage struct{ Name, TenantID string }
const StageDeveloper = "developer"

type Item struct {
    ID                          string  // "REQ-" + 32 hex
    Kind                        string  // support.IntakeBug | support.IntakeFeature
    Summary, Details, Level     string
    AppName, AppVersion         string
    State                       State
    Ladder                      []Stage // stages still to pass, current first; empty at the developer stage
    RejectedBy                  string  // stage name, or StageDeveloper
    RejectReason                string
    MergedInto                  string
    IssueNumber                 int
    IssueURL                    string
    Quote                       *int64  // minor units; nil = none
    Version                     int     // optimistic lock
    CreatedAt, UpdatedAt        time.Time
}
func (i *Item) Stage() Stage        // Ladder[0], or Stage{Name: StageDeveloper} when empty
func (i *Item) AtDeveloper() bool   // with_developer, accepted, quoted or agreed

type Source struct {
    ID, ItemID, IntakeID, TicketID, TenantID, UserKey string
    Language, Original, RecordingID                   string
    Ladder                                            []Stage // the requester's full ladder, lowest first
    Dropped                                           bool
    Payer                                             string  // "", a stage name, or "requester"
    Offer                                             *int64  // price shown to the requester
    CreatedAt                                         time.Time
}
type History struct {
    ID, ItemID string; From, To State; Stage Stage
    By, Reason string; At time.Time
}
type Decision struct { // pricing, one per item and stage
    ItemID string; Stage Stage; Choice string // "pass" | "pay" | "decline"
    Price int64; By string; At time.Time
}
type Refusal struct{ IntakeID, TicketID, TenantID, Summary, Reason string; CreatedAt time.Time }
type Boundaries struct{ Allowed, Refused []string; Notes string }
type Job struct {
    ID, ItemID, Kind, Payload string // Payload is JSON
    Seq int64; Tries int; RunAt time.Time
    Holder string; LeaseUntil time.Time; Parked bool; LastError string
}
// Job kinds: "dedupe", "notify", "issue_create", "issue_update", "issue_comment", "issue_close", "issue_label"

var ErrNotFound, ErrConflict, ErrInvalidMove, ErrTrackerDecides, ErrPricingOff, ErrBelowFloor, ErrInvalid error

func CanMove(kind string, from, to State, pricing bool) bool
func GenerateItemID() string

type ItemArrivedEvent struct{ Item *Item; Stage Stage }
type ItemChangedEvent struct{ Item *Item; From, To State }
type ErrorEvent struct{ ItemID, Op string; Err error } // Op: "ingest","job","tracker","provider","store","http"
```

- [ ] **Step 1: Failing test** `TestCanMove`: a table of every (from, to) pair for features and bugs with pricing on and off. Allowed, and nothing else: `pending→pending`, `pending→with_developer`, `pending→rejected`; `with_developer→accepted|rejected|done`; `accepted→done|rejected|with_developer`; `done→with_developer`; `rejected→with_developer`; any of `pending|with_developer|accepted→merged`; and only for features with pricing on: `with_developer→quoted`, `accepted→quoted`, `quoted→agreed|rejected|done|quoted|with_developer|accepted`, `agreed→done|rejected|with_developer`. Also `TestStageOfItem` for `Stage()` and `AtDeveloper()`.
- [ ] **Step 2:** Run `go test ./pkg/requests/`; expect compile failure.
- [ ] **Step 3: Implement** the types and `CanMove` as a lookup table.
- [ ] **Step 4:** Run; expect PASS.
- [ ] **Step 5: Commit** `feat(requests): item types and state machine`.

### Task 4: Store interface, memory store, contract test

**Files:** Create `pkg/requests/store.go`, `memory.go`, `requeststest/contract.go`, `memory_test.go`.

**Interfaces — Produces:**

```go
type ItemFilter struct {
    States []State; Kind string
    Stage  *Stage   // pending items whose Stage() equals it
    DecidedBy *Stage // items with a history row made at this stage
    Limit, Offset int
}
type Reader interface {
    Item(ctx, id string) (*Item, error)                    // ErrNotFound
    Items(ctx, f ItemFilter) ([]*Item, error)              // bugs: urgent, high, normal, low; then oldest first
    Sources(ctx, itemID string) ([]*Source, error)         // oldest first
    SourceByIntake(ctx, intakeID string) (*Source, error)  // ErrNotFound
    History(ctx, itemID string) ([]*History, error)
    Decisions(ctx, itemID string) ([]*Decision, error)
    Refusals(ctx, limit, offset int) ([]*Refusal, error)   // newest first
    Boundaries(ctx) (*Boundaries, error)                   // empty value when unset
    Mark(ctx) (time.Time, error)                           // intake catch-up high-water mark
}
type Tx interface {
    Reader
    InsertItem(ctx, *Item) error
    UpdateItem(ctx, *Item) error        // ErrConflict unless stored Version == i.Version; then Version++
    InsertSource(ctx, *Source) error    // ErrConflict when IntakeID is already known
    UpdateSource(ctx, *Source) error
    AddHistory(ctx, *History) error
    PutDecision(ctx, *Decision) error   // one per (ItemID, Stage); replaces
    ClearDecisions(ctx, itemID string) error
    InsertRefusal(ctx, *Refusal) error  // silently ignores a known IntakeID
    PutBoundaries(ctx, *Boundaries) error
    SetMark(ctx, time.Time) error
    Enqueue(ctx, *Job) error            // silently ignores a known Job.ID; sets Seq
}
type Store interface {
    Reader
    Tx(ctx context.Context, fn func(tx Tx) error) error // all or nothing
    ClaimJob(ctx, holder string, lease time.Duration, now time.Time) (*Job, error) // nil, nil when none
    FinishJob(ctx, id, holder string) error
    FailJob(ctx, id, holder, errText string, runAt time.Time, park bool) error
    ParkedJobs(ctx) ([]*Job, error)
    RetryJob(ctx, id string, now time.Time) error // un-park, Tries = 0
}
func NewMemoryStore() *MemoryStore
// requeststest
func RunStoreContract(t *testing.T, open func(t *testing.T) requests.Store)
```

`ClaimJob` returns the lowest-`Seq` job that is not parked, has `RunAt <= now`, has no live lease, and has no earlier unfinished, unparked job for the same `ItemID`. Claiming sets `Holder` and `LeaseUntil = now + lease`. `FinishJob` and `FailJob` do nothing when the holder no longer matches.

- [ ] **Step 1: Write the contract** as subtests of `RunStoreContract`: `ItemRoundTrip` (every field, Unicode text, nil and set `Quote`); `UpdateConflict` (two copies of one item: second `UpdateItem` gives `ErrConflict`); `TxRollsBack` (fn returns an error after `InsertItem` and `Enqueue`: neither exists); `SourceUniquePerIntake`; `ItemsFilters` (state, kind, stage, decided-by; bug severity order); `JobOrderPerItem` (job 2 of an item is not claimable while job 1 is unfinished, a job of another item is); `JobLease` (a claimed job is not claimable until the lease passes, then it is; the first holder's `FinishJob` is ignored); `JobParkAndRetry` (a parked job is skipped, does not block the item's next job, appears in `ParkedJobs`, and is claimable after `RetryJob`); `EnqueueSameIDOnce`; `ConcurrentClaims` (20 goroutines, 50 jobs: each job claimed exactly once); `BoundariesAndMark`; `RefusalsNewestFirst`.
- [ ] **Step 2:** `memory_test.go` calls `requeststest.RunStoreContract` with `NewMemoryStore`; run; expect failure.
- [ ] **Step 3: Implement `MemoryStore`:** one mutex; `Tx` works on a deep copy and swaps it in on success.
- [ ] **Step 4:** Run with `-race`; expect PASS.
- [ ] **Step 5: Commit** `feat(requests): store interface, memory store and contract test`.

### Task 5: SQL store

**Files:** Create `pkg/requests/sql.go`, `sql_test.go`; create `integration/requests_test.go`.

**Interfaces — Produces:** `func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*SQLStore, error)` and `func (s *SQLStore) Migrate(ctx context.Context) error`. Tables `<prefix>request_items`, `request_sources`, `request_history`, `request_decisions`, `request_refusals`, `request_settings`, `request_jobs`.

- [ ] **Step 1: Failing tests.** `sql_test.go` runs `RunStoreContract` on SQLite (same driver and DSN style as `pkg/support/sql_test.go`). `integration/requests_test.go` adds `TestRequestsSQLStore`, which runs the contract for every backend from `sqlBackends(t)` with a `suffix()` prefix.
- [ ] **Step 2:** Run `go test ./pkg/requests/ -run SQL`; expect failure.
- [ ] **Step 3: Implement.** Ladders and the boundaries are stored as JSON text. `UpdateItem` is `UPDATE ... SET ..., version = version + 1 WHERE id = ? AND version = ?` and maps zero affected rows to `ErrConflict`. `ClaimJob` selects the candidate, then claims it with a conditional `UPDATE ... WHERE id = ? AND (holder = '' OR lease_until < ?)` and tries the next candidate when zero rows change. Idempotent inserts use `Dialect.InsertIgnore`. Write first inside a transaction, as `pkg/support/sql.go` does.
- [ ] **Step 4:** Run `go test -race ./pkg/requests/`; then `cd integration && go vet ./... && go test -run TestRequestsSQLStore ./...` (SQLite runs locally; MySQL and PostgreSQL run in CI). Expect PASS.
- [ ] **Step 5: Commit** `feat(requests): SQL store on SQLite, MySQL and PostgreSQL`.

### Task 6: Queue core: intake to item, approve and reject, access

**Files:** Create `pkg/requests/queue.go`, `approve.go`, `queue_test.go`, `approve_test.go`.

**Interfaces — Consumes:** Tasks 2 to 4. **Produces:**

```go
type Pricing struct{ Enabled bool; Currency string } // Currency default "USD"
type Config struct {
    Store    Store            // required
    Support  *support.Service // required
    Ladder   func(ctx context.Context, t *support.Ticket) []Stage
    Provider ai.Provider      // nil = no duplicate check
    Budget   ai.Budget
    Tracker  Tracker          // nil = the developer decides in the app (Task 9 defines Tracker)
    Pricing  Pricing
    AcceptedLabel string      // default "accepted"
    Now      func() time.Time
}
func New(cfg Config) (*Queue, error)
func (q *Queue) Attach()                  // SetBoundaries hook + listens for the two intake events
func (q *Queue) OnEvent(fn func(event any))
func (q *Queue) Ingest(ctx context.Context, t *support.Ticket, in *support.Intake) error // idempotent
func (q *Queue) CatchUp(ctx context.Context) (int, error)

type Approver struct{ ID, Name, Stage, TenantID string; Developer bool }
func (q *Queue) Waiting(ctx, a *Approver) ([]*Item, error)
func (q *Queue) Decided(ctx, a *Approver) ([]*Item, error)          // read-only view
func (q *Queue) DeveloperItems(ctx, a *Approver, states []State) ([]*Item, error)
type ItemView struct{ Item *Item; Count int; History []*History; Sources []*SourceView; CanAct bool }
type SourceView struct{ ID, Original string; HasRecording bool }
func (q *Queue) Open(ctx, a *Approver, id string) (*ItemView, error) // ErrNotFound when not allowed
func (q *Queue) Approve(ctx, a *Approver, id string) error
func (q *Queue) Reject(ctx, a *Approver, id, reason string) error    // ErrInvalid when reason is blank
func (q *Queue) GetBoundaries(ctx, a *Approver) (*Boundaries, error) // developer only, else ErrNotFound
func (q *Queue) SetBoundaries(ctx, a *Approver, b *Boundaries) error
func (q *Queue) Refusals(ctx, a *Approver, limit, offset int) ([]*Refusal, error)
```

Rules to implement:
- `Ingest`: an intake with status `refused` becomes a `Refusal`. Otherwise, in one transaction: insert the source (a known intake ID ends the call with nil), create the item, add history, enqueue jobs. A feature starts `pending` with `Ladder = clean(cfg.Ladder(ctx, t))`, or `with_developer` when that is empty. A bug starts `with_developer`. `clean` drops stages with an empty name, the name `developer`, and repeats.
- Jobs on entering a stage, in this order: `notify` (one per source), `dedupe`, and at the developer stage with a tracker `issue_create`. The notify payload is `{"source": id, "notice": key, "args": {...}}`; keys: `received`, `approved`, `rejected`, `joined`, `with_developer`, `accepted`, `price`, `paid_for`, `dropped`, `done`.
- The listener calls `Ingest` with a 5-second background context and reports failures as `ErrorEvent{Op: "ingest"}`. It never calls the support service.
- `CatchUp` lists intakes with `Since = Mark - 10 minutes`, ingests each (loading its ticket from `Support.Store()`), then sets the mark to the newest `CreatedAt` seen. A chat store that is not a `support.IntakeStore` makes it a no-op.
- The boundaries hook returns `""` when nothing is saved, else lines `Allowed:` and `Refused:` with one rule per line, then the notes.
- May act: the item is `pending`, `a.Stage != ""`, `a.Stage == item.Stage().Name`, and `a.TenantID == ""` or equals the stage's tenant. May open: may act; or the stage decided it earlier (history); or `a.Developer` and the item has reached the developer stage at some point.
- A source's `Original` and `HasRecording` are shown only when some stage in that source's `Ladder` has `Name == a.Stage` (non-empty) and a matching tenant. Otherwise the view lists the source with both blank.
- `Approve` pops the ladder; `Reject` sets `RejectedBy` to the stage name. Both write history with `Stage` and `By`, enqueue notices, and return `ErrConflict` on a lost race.
- Events fire after the transaction commits.

- [ ] **Step 1: Failing tests**
  - `TestFeatureStartsAtFirstStage`, `TestFeatureWithEmptyLadderGoesToDeveloper`, `TestBugGoesToDeveloper` (assert state, ladder, history and the exact job kinds in order).
  - `TestIngestTwiceMakesOneItem`.
  - `TestLadderIsCleaned`: hook returns `{"", "t1"}`, `{"owner", "t1"}`, `{"developer", ""}`, `{"owner", "t1"}`, `{"super_admin", ""}`; the item's ladder is `owner/t1, super_admin`.
  - `TestRefusedIntakeBecomesRefusal`: no item, one refusal with the summary and reason.
  - `TestListenerIngestsFromARealTurn`: a `support.Service` with `ai.NewFake` calling `request_feature`; after the turn the item exists and the turn did not deadlock.
  - `TestCatchUpFindsMissedIntakes`: add an intake straight to the chat store; `CatchUp` returns 1, a second call returns 0.
  - `TestApproveClimbs` (owner then super admin then `with_developer`), `TestRejectEnds` (state, `RejectedBy`, a `rejected` notice per source carrying the reason), `TestRejectNeedsReason`.
  - `TestDoubleDecisionConflicts`: two goroutines approve; one gets `ErrConflict`; the ladder moved one step.
  - `TestAccess`: owner of `t1` cannot open or act on a `t2` item (`ErrNotFound`); a super admin with `TenantID ""` can act at `super_admin`; `Approver{Stage: ""}` sees nothing in `Waiting` and gets `ErrNotFound` from `Open`, `Approve` and `Reject` on a `with_developer` item; the developer gets `ErrNotFound` on an item still `pending`; a stage that approved can still `Open` (with `CanAct == false`).
  - `TestSourceWordsAreScoped`: owner of `t1` sees the original words; the developer sees blank `Original` and `HasRecording == false`.
  - `TestBoundariesOnlyForDeveloper`, `TestBoundariesReachTheAssistant` (after `SetBoundaries` and `Attach`, a turn's system prompt contains the refused rule).
- [ ] **Step 2:** Run; expect failure. **Step 3:** Implement. **Step 4:** Run with `-race`; expect PASS.
- [ ] **Step 5: Commit** `feat(requests): intake ingestion, approval ladder and access rules`.

### Task 7: The worker and requester notices

**Files:** Create `pkg/requests/worker.go`, `notices.go`, `worker_test.go`, `notices_test.go`.

**Interfaces — Produces:**
- `func (q *Queue) Work(ctx context.Context) (done int, err error)`: runs `CatchUp`, then claims and runs jobs until none is due.
- `func (q *Queue) Run(ctx context.Context, every time.Duration)`: calls `Work` until `ctx` ends; never panics out.
- `func (q *Queue) Parked(ctx, a *Approver) ([]*Job, error)` and `RetryParked(ctx, a *Approver, jobID string) error` (developer only).
- `func noticeText(key, lang string, args map[string]string) string`.
- Internal: `q.handlers map[string]func(ctx context.Context, j *Job) error`; later tasks register `dedupe` and the `issue_*` kinds. An unregistered kind finishes as a no-op.

Rules: lease 2 minutes. On a handler error: `Tries++`, report `ErrorEvent{Op: "job"}`, retry after a growing delay, park after the last try (delays and the try count are the implementer's choice; make both fields of `Queue` so tests can shorten them). The `notify` handler calls `Support.PostNotice(ctx, source.TicketID, text, job.ID)`; an error wrapping `support.ErrTicketNotFound` finishes the job. Notices never include another tenant's name or another requester's words; the `rejected` notice includes the approver's reason.

- [ ] **Step 1: Failing tests**
  - `TestNotifyPostsInTheTicketLanguage`: a Sinhala ticket gets the Sinhala `received` text; an unknown language gets English.
  - `TestEveryNoticeHasSixLanguages`: every key has non-empty text in all six languages, and every `{name}` placeholder used in English appears in each translation.
  - `TestNotifyIsNotRepeated`: run the same job twice (finish is skipped the first time by a lease expiry); the ticket has one notice.
  - `TestNotifyForMissingTicketFinishes` (Review Focus 4): the job is gone and not parked.
  - `TestFailingJobRetriesThenParks`: a handler that always fails is tried the configured number of times, then appears in `Parked`; `RetryParked` makes it run again; a non-developer gets `ErrNotFound`.
  - `TestParkedJobDoesNotBlockTheItem`.
  - `TestTwoWorkersRunEachJobOnce`: two `Queue` values on one store, 40 notify jobs, both `Work` concurrently: 40 notices in total.
  - `TestRunStopsWithContext`.
- [ ] **Step 2 to 4:** Run (fail), implement, run with `-race` (pass).
- [ ] **Step 5: Commit** `feat(requests): outbox worker and requester notices`.

### Task 8: Duplicates

**Files:** Create `pkg/requests/dedupe.go`, `dedupe_test.go`.

**Interfaces — Produces:** the `dedupe` job handler; `func (q *Queue) Merge(ctx, a *Approver, id, into string) error`.

Rules:
- Targets for an item: same kind, not itself, and either (below the developer) `pending` with an identical `Ladder`, or (at the developer stage) `with_developer` or `accepted`. Never `quoted`, `agreed`, `done`, `rejected` or `merged`.
- Narrow by shared words in the summaries, then ask the provider once: a system prompt describing the task, one user message listing the new summary and details and the numbered candidates, and one tool `same_request` with an integer argument `match` (0 = none). Any reply without a valid `same_request` call means no match.
- Budget key: the stage's tenant, or `"app"` when it has none. `Allow` before the call, `Spend` after. No provider, an error, or over budget: no merge, and an `ErrorEvent{Op: "provider"}` for errors.
- Merging (one transaction): the newer item (by `CreatedAt`) becomes `merged` with `MergedInto`; its sources move to the older item; history on both; a `joined` notice per moved source; if the older item has an issue, `issue_comment` (`+1`, new count) and `issue_update`; if the newer item has an issue, `issue_comment` linking the older issue, then `issue_close`.
- When the check ends with no merge, fire `ItemArrivedEvent` for the stage.
- `Merge` by hand follows the same target rules (else `ErrInvalid`); a stage approver may merge two items waiting at their stage, the developer two developer-stage items.

- [ ] **Step 1: Failing tests** (`ai.NewFake` for the provider): `TestMergeAtTenantStage`; `TestMergeAtSharedStage` (two tenants approved separately, count 2 at `super_admin`); `TestMergeAtDeveloper` (both with issues: asserts the four tracker jobs); `TestDifferentLaddersDoNotMerge`; `TestNeverMergesIntoQuotedOrAgreed`; `TestNoProviderNoMerge`; `TestProviderErrorNoMerge`; `TestOverBudgetNoMerge`; `TestDuplicateCheckSendsOnlySummaries` (the fake's recorded request contains neither the tenant IDs, the user keys, nor the original words used in the test); `TestMovedRequestersAreTold`; `TestArrivedEventOnlyWithoutMerge`; `TestManualMergeRules`.
- [ ] **Step 2 to 4:** Run (fail), implement, run with `-race` (pass).
- [ ] **Step 5: Commit** `feat(requests): duplicate detection and merging`.

### Task 9: Tracker, issue text, `Resolve`, `Sync`, developer actions

**Files:** Create `pkg/requests/tracker.go`, `developer.go`, `tracker_test.go`, `developer_test.go`.

**Interfaces — Produces:**

```go
type Quote struct{ Free bool; Amount int64; CommentID int64 } // Amount in minor units
type Issue struct {
    Number int; URL string; Open bool
    CloseReason string   // "completed" | "not_planned" | ""
    Labels []string
    Quote  *Quote        // the latest trusted /quote, or nil
    Reason string        // text after the closer's last trusted /reason, or ""
}
type NewIssue struct{ Title, Body string; Labels []string }
type Tracker interface {
    Find(ctx context.Context, marker string, since time.Time) (*Issue, error) // nil, nil when none
    Create(ctx context.Context, in NewIssue) (*Issue, error)
    Get(ctx context.Context, number int) (*Issue, error)
    Update(ctx context.Context, number int, body string) error
    AddLabel(ctx context.Context, number int, label string) error
    Comment(ctx context.Context, number int, text string) error
    Close(ctx context.Context, number int, reason string) error // "not_planned"
}
type WebhookTracker interface { // optional
    Webhook(h http.Header, body []byte) (issue int, relevant bool, err error) // ErrBadSignature
}
var ErrBadSignature error
func Marker(itemID string) string            // "<!-- golaravel-request:" + itemID + " -->"
func IssueTitle(i *Item) string              // at most 200 runes
func IssueBody(i *Item, count int) string    // at most 60000 runes, ends with Marker
func Resolve(i *Item, is *Issue, pricing bool, acceptedLabel string) (to State, quote *int64, note string)
func NewFakeTracker() *FakeTracker           // records calls; lets a test set an issue's facts
func (q *Queue) SyncIssue(ctx context.Context, number int) error
func (q *Queue) Sync(ctx context.Context) (changed int, err error)
// without a tracker (ErrTrackerDecides with one):
func (q *Queue) Accept(ctx, a *Approver, id string) error
func (q *Queue) Done(ctx, a *Approver, id string) error
func (q *Queue) DeveloperReject(ctx, a *Approver, id, reason string) error
func (q *Queue) Reopen(ctx, a *Approver, id string) error
```

`Resolve` applies only to an item with an issue that is at the developer stage, `done`, or `rejected` with `RejectedBy == StageDeveloper`:

| Issue facts | Result |
|---|---|
| closed, reason `completed` | `done` |
| closed, any other reason | `rejected` (reason: fixed sentence plus `Issue.Reason`) |
| open, priced quote, feature, pricing on, item `agreed` at the same amount | `agreed` (no change) |
| open, priced quote, feature, pricing on, item `agreed` at another amount | no change; note `quote_after_agreed` |
| open, priced quote, feature, pricing on, otherwise | `quoted` with that amount |
| open, quote present but pricing off or a bug | ignore the quote; note `quote_not_applicable`; continue below |
| open, free quote or the accepted label | `accepted` |
| open, otherwise | `with_developer` |

An event on the issue of a `merged` item changes nothing and gives the note `merged`. A note becomes one `issue_comment` job whose ID is derived from the item ID, the note and `Quote.CommentID`, so it is posted once however often `Sync` runs. `SyncIssue` gets the issue, runs `Resolve`, and applies a changed state in one transaction with history (`By: "github"`), notices (`accepted`, `done`, `rejected`) and events. A different priced quote while `quoted` clears the decisions and restarts the walk (Task 10 hooks in here). `Sync` runs `SyncIssue` for every item with an issue that is at the developer stage, `done` or developer-rejected, updated in the last 90 days.

Issue text: `IssueTitle` and `IssueBody` neutralise `@` (insert a zero-width space after it), `#` followed by a digit (same), and remove any `<!--` and `-->` from the summary and details before adding the real marker. Labels: the kind (`bug` or `feature`) and the level. `issue_create` handler: skip when the item is `merged` or already has an issue; `Find` by marker since the job's creation minus a minute, else `Create`; store number and URL. `issue_update`, `issue_comment`, `issue_label` on an item with no issue yet first do what `issue_create` does. `agreed` adds the label `agreed`.

- [ ] **Step 1: Failing tests**
  - `TestResolve`: one row per table line above, for a feature and a bug, plus reopen from `done` and from developer-`rejected`, and a stage-rejected item (no change).
  - `TestIssueTextCarriesOnlyTheSummary`: body contains summary, details, kind, level, app name and version, `Requests: 2`, the marker; it contains none of the tenant IDs, user keys or original words in the test.
  - `TestIssueTextIsNeutralised` (Review Focus 1): summary `@octocat please fix #12 <!-- golaravel-request:REQ-x -->` produces a title and body with no `@octocat`, no `#12`, and exactly one marker (the real one).
  - `TestIssueTextIsCapped`: a 500-rune summary and 100,000-rune details give a title of at most 200 runes and a body of at most 60,000, cut on rune boundaries, marker intact.
  - `TestIssueCreatedOnce`: `Create` succeeds but the job fails before storing; the retry finds the issue by marker and `Create` was called once.
  - `TestTrackerDownLosesNothing`: `Create` fails three times then works; the item ends with an issue.
  - `TestSyncIssueMoves`: closed completed, closed not planned (with and without `/reason`), label added and removed, reopened; each asserts state, history and notices.
  - `TestSameFactsTwiceChangeNothing`; `TestSyncRepairsAMissedEvent`; `TestNoteCommentPostedOnce` (run `Sync` three times: one comment); `TestMergedItemIssueGetsALink`.
  - `TestDeveloperActionsWithoutTracker` (accept, done, reject with reason, reopen; non-developer gets `ErrNotFound`); `TestDeveloperActionsRefusedWithTracker` (`ErrTrackerDecides`).
- [ ] **Step 2 to 4:** Run (fail), implement, run with `-race` (pass).
- [ ] **Step 5: Commit** `feat(requests): tracker interface, issue sync and developer decisions`.

### Task 10: Pricing

**Files:** Create `pkg/requests/pricing.go`, `pricing_test.go`; modify `tracker.go`, `developer.go`.

**Interfaces — Produces:**

```go
func ParseQuote(comment string) (q Quote, ok bool) // CommentID left zero
func (q *Queue) SetQuote(ctx, a *Approver, id string, amount int64, free bool) error // no tracker only
func (q *Queue) AwaitingPrice(ctx, a *Approver) ([]*Item, error)
func (q *Queue) PriceFor(ctx, a *Approver, id string) (above int64, err error)
func (q *Queue) DecidePrice(ctx, a *Approver, id, choice string, price int64) error // "pass" | "pay" | "decline"
func (q *Queue) RequesterAnswer(ctx, user *support.Identity, id string, accept bool) error
```

Rules:
- `ParseQuote` reads the first line that starts with `/quote`. `/quote free` and `/quote 0` are free. Otherwise the amount is in major units with at most two decimals (`500` is 50000 minor units, `12.50` is 1250). Negative, non-numeric, more than two decimals, or above 1,000,000,000 major units: not a quote.
- Every pricing method returns `ErrPricingOff` when pricing is off, and `ErrInvalid` for a bug.
- Walk, per source, from the top of its `Ladder` down, starting at the item's quote: `pass` replaces the running price; `pay` makes that stage the payer; `decline` drops the source; a stage with no decision is where the source waits. A source that passes every stage gets `Offer` set and one `price` notice with the amount and currency.
- `DecidePrice`: the approver's stage must be where at least one source waits (else `ErrNotFound`); `pass` below the price from above returns `ErrBelowFloor` (when sources differ above this stage, the highest); one decision per item and stage, and a second attempt returns `ErrConflict`.
- `RequesterAnswer` finds the source by `user.UserKey` and `user.TenantID` on that item with an `Offer` set (else `ErrNotFound`); accept sets `Payer = "requester"`, decline drops it.
- After each change: dropped sources get a `dropped` notice; sources below a paying stage get `paid_for`. When every remaining source has a payer the item becomes `agreed` (job `issue_label` with `agreed`); when none remains it becomes `rejected` with `RejectedBy = StageDeveloper` and, with a tracker, an `issue_comment` saying every requester declined.
- A free quote behaves as `accepted`: no walk.

- [ ] **Step 1: Failing tests**
  - `TestParseQuote` (Review Focus 5): `/quote 500`→50000; `/quote 12.50`→1250; `/quote 0` and `/quote free`→free; `/quote -5`, `/quote abc`, `/quote 1.999`, `/quote 99999999999999`→not ok; `Thanks!\n/quote 500\nmore`→50000; `please /quote 500`→not ok.
  - `TestPricingOffHidesEverything`; `TestBugsAreNeverPriced`.
  - `TestFloorPerLevel`: quote 50000; super admin passes 60000; owner passing 55000 gets `ErrBelowFloor`, 60000 is accepted; the requester's notice says 600.00 and the currency.
  - `TestStagePays`: the owner pays; the requester gets `paid_for` with no amount; the item is `agreed`; the issue gets the label.
  - `TestRequesterAccepts`, `TestRequesterDeclinesOneBranch` (two tenants: one declines and is dropped, the item is `agreed` on the other), `TestAllDecline` (`rejected`).
  - `TestSharedStageDecidesOnce`; `TestOnlyTheWaitingStageMayDecide`; `TestWrongRequesterNotFound`.
  - `TestNewQuoteRestartsTheWalk`; `TestQuoteAfterAgreedIsRefusedWithANote`; `TestFreeQuoteAccepts`.
- [ ] **Step 2 to 4:** Run (fail), implement, run with `-race` (pass).
- [ ] **Step 5: Commit** `feat(requests): quotes, margins and payers (off by default)`.

### Task 11: The GitHub driver

**Files:** Create `pkg/requests/github/github.go`, `webhook.go`, `github_test.go`, `webhook_test.go`, `live_test.go`.

**Interfaces — Produces:**

```go
type Config struct {
    Repo, Token   string // Repo is "owner/name"
    WebhookSecret string
    BaseURL       string        // default "https://api.github.com"
    Timeout       time.Duration // default 30s
    Client        *gohttp.Client // pkg/http client; tests pass a faked one
}
func New(cfg Config) (*Tracker, error) // implements requests.Tracker and requests.WebhookTracker
```

REST calls, each with headers `Authorization: Bearer <token>`, `Accept: application/vnd.github+json`, `X-GitHub-Api-Version: 2022-11-28`:
- create `POST /repos/{repo}/issues` with `title`, `body`, `labels`;
- get `GET /repos/{repo}/issues/{n}` (`state`, `state_reason`, `labels[].name`, `html_url`, `closed_by.login`);
- comments `GET /repos/{repo}/issues/{n}/comments?per_page=100&page=N` until a short page (`id`, `body`, `user.login`, `author_association`);
- update `PATCH /repos/{repo}/issues/{n}` with `body`; close with `state: "closed"`, `state_reason: "not_planned"`;
- label `POST /repos/{repo}/issues/{n}/labels`; comment `POST /repos/{repo}/issues/{n}/comments`;
- find `GET /repos/{repo}/issues?state=all&sort=created&direction=desc&since=<RFC3339>&per_page=100`, skipping entries that have a `pull_request` key, matching the marker in `body`.

`Get` fills `Issue.Quote` from the last comment that `requests.ParseQuote` accepts and whose `author_association` is `OWNER`, `MEMBER` or `COLLABORATOR`, and `Issue.Reason` from the last such comment by `closed_by.login` that starts with `/reason`. `Webhook` checks `X-Hub-Signature-256` (`sha256=` plus the hex HMAC-SHA256 of the raw body, compared in constant time; an empty configured secret refuses everything), then returns the issue number for `X-GitHub-Event` values `issues` and `issue_comment`, and `relevant == false` for anything else, including `ping`. Errors name the status and GitHub's `message` field only.

- [ ] **Step 1: Failing tests** (against `pkg/http`'s fake): one per call asserting method, path, headers and JSON body; `TestGetReadsOnlyTrustedCommands` (a `/quote 1` from `NONE` and `CONTRIBUTOR` is ignored, an earlier `MEMBER` quote wins; `/reason` only from the closer); `TestCommentsArePaged` (250 comments, quote on page 3); `TestFindSkipsPullRequests`; `TestErrorsNeverContainTheToken` (401, 403, 404, 422, 500 and a transport error); `TestWebhookSignature` (good, wrong, missing, wrong prefix, empty secret); `TestWebhookEvents` (`issues`, `issue_comment`, `ping`, unknown, malformed JSON); `TestNewValidates` (repo without a slash, empty token).
  `live_test.go` holds `TestLive`, skipped unless `GOLARAVEL_TEST_GITHUB_LIVE=1`, `GOLARAVEL_TEST_GITHUB_REPO` and `GITHUB_TOKEN` are set: create, find by marker, comment, label, get, close as not planned, get again.
- [ ] **Step 2 to 4:** Run (fail), implement, run (pass; `TestLive` skips).
- [ ] **Step 5: Commit** `feat(requests): GitHub issue driver and webhook check`.

### Task 12: HTTP routes

**Files:** Create `pkg/requests/http.go`, `http_test.go`.

**Interfaces — Produces:**

```go
type Options struct {
    Approver func(c *gcontext.Context) (*Approver, error)         // required; Mount panics when nil
    User     func(c *gcontext.Context) (*support.Identity, error) // nil = no requester pricing routes
    DecisionsPerMinute int   // default 60, per approver ID
    MaxWebhookBytes    int64 // default 1 << 20
}
func Mount(r router, prefix string, q *Queue, opts Options) // same router type support.Mount takes
```

Routes, exactly as the spec's Routes section lists them, plus `GET {prefix}/page.js` and `{prefix}/page.css`. Also `GET {prefix}/items?view=waiting|decided|developer|price` (default `waiting`; `developer` takes `state=`). Routes that depend on configuration are not registered at all otherwise: pricing routes need `Pricing.Enabled`; `accept`, `done`, `reopen`, `quote` and the developer's `reject` are refused with 409 `tracker_decides` when a tracker is set; the webhook route needs a `WebhookTracker`.

Responses: JSON, same envelope and error style as `pkg/support/http.go`. `ErrNotFound` → 404 `not_found` (one shared body), `ErrConflict` → 409 `conflict`, `ErrInvalid`/`ErrInvalidMove`/`ErrBelowFloor` → 422 with a code, `ErrTrackerDecides` → 409, anything else → 500 `server_error` plus an `ErrorEvent{Op: "http"}`. An `Approver` hook error or nil → 401. The webhook answers 401 on `ErrBadSignature`, 413 above the size cap, 202 otherwise; it calls `SyncIssue` and answers 202 even for an issue no item owns. The recording route checks the source belongs to the item and is visible to the approver, loads it with `Support.OpenRecording`, checks the returned ticket ID equals the source's, and serves it with `http.ServeContent`, as slice 1 does. Item JSON never includes `UserKey`, `TicketID` or `TenantID` of a source.

- [ ] **Step 1: Failing tests:** every route's happy path; `TestSame404ForUnknownAndForbidden` (byte-equal bodies); `TestSecondDecision409`; `TestRejectWithoutReason422`; `TestPricingRoutesAbsentWhenOff` (404 from the router); `TestDeveloperRoutesWithTracker409`; `TestBoundariesRoutesDeveloperOnly`; `TestRecordingScopedToStage` (owner of another tenant and the developer get 404); `TestItemJSONHasNoRequesterIdentity`; `TestWebhook` (bad signature 401, oversized 413, unknown issue 202, real event moves the item); `TestRateLimit`; `TestUnauthenticated401`.
- [ ] **Step 2 to 4:** Run (fail), implement, run with `-race` (pass).
- [ ] **Step 5: Commit** `feat(requests): HTTP routes`.

### Task 13: The requests page

**Files:** Create `pkg/requests/page.templ`, `page_templ.go` (generated), `page.js`, `page.css`, `page_test.go`.

**Interfaces — Produces:** `type PageProps struct{ Prefix, Lang string; Developer bool }` and `func Page(p PageProps) templ.Component`.

The page, built the way `pkg/support/widget.{templ,js,css}` is (same CSRF handling, same no-dependency JavaScript, labels in the six languages with English fallback, right-to-left for Arabic):
- a list of items waiting for me: kind, level, count, summary; tabs for "decided" and, for the developer, "with the developer" (each with a link to its issue), "refusals", "rules" and "failed jobs";
- an item: summary, details, each visible requester's words, an audio player per recording, history, and Approve, Reject (a reason is required before the button works) and Merge;
- the rules editor: two lists (allowed, refused) and a notes box, saved with `PUT {prefix}/boundaries`;
- failed jobs with a Retry button.

All server text is inserted with `textContent`, never `innerHTML`. After an action the list reloads; a 409 shows "someone else already decided" and reloads.

- [ ] **Step 1: Failing test** `TestPageRenders`: the component renders the prefix, the language, script and stylesheet URLs under the prefix, and no developer tabs when `Developer` is false. `TestPageAssetsServed`: both assets answer 200 with the content types and cache headers the widget's assets use.
- [ ] **Step 2:** Run; expect failure. **Step 3:** Implement; generate `page_templ.go`.
- [ ] **Step 4:** Run the tests. Then check it in a real browser with the pre-installed Playwright Chromium (`--trace off`), against a throwaway server using the memory stores and `ai.NewFake`: list loads; open an item; approve; reject with and without a reason; a text containing `<img src=x onerror=alert(1)>` shows as text; the rules save and reload; Arabic renders right to left; a narrow (375px) viewport is usable. Stop the server afterwards. Record in the report which checks ran and which did not.
- [ ] **Step 5: Commit** `feat(requests): requests page`.

### Task 14: End-to-end test, docs, changelog

**Files:** Create `pkg/requests/e2e_test.go`, `pkg/requests/example_test.go`, `docs/requests.md`; modify `integration/requests_test.go`, `integration/support_ai_test.go`, `docs/support-chat.md`, `CHANGELOG.md`.

- [ ] **Step 1: End-to-end tests** (memory stores, `ai.NewFake`, `FakeTracker`):
  - `TestFeatureFromChatToDone`: a user asks in the chat; the AI calls `request_feature`; owner approves; super admin approves; an issue is created; the label `accepted` is set; the issue is closed as completed. Assert the requester's ticket holds, in order, the notices `received`, `approved`, `approved`, `with_developer`, `accepted`, `done`.
  - `TestBugFromChatToRejected` with a `/reason`.
  - `TestRefusalNeverQueues`: boundaries set; the AI calls `refuse_request`; no item, one refusal, no tracker call.
  - `TestNoTrackerNoProvider`: the whole feature path with neither configured, decided on the routes.
  - `TestProcessRestartLosesNothing`: ingest, drop the `Queue`, build a new one on the same stores, `Work`; the notice and the issue exist.
- [ ] **Step 2:** In `integration/`, add `TestRequestsQueueOnSQL`: `TestFeatureFromChatToDone` on each backend with `support.NewSQLStore` and `requests.NewSQLStore` in the same database; and extend the support store test to assert `Reason`, `RecordingID` and `Since`.
- [ ] **Step 3:** Run `go build ./... && go vet ./... && go test ./...` at the root, and `go vet ./... && go test ./...` in `integration/`. Expect PASS.
- [ ] **Step 4: Docs.** `docs/requests.md`: what the queue does, wiring (`New`, `Attach`, `Mount`, starting `Run`, calling `Sync` from the scheduler), the ladder and approver hooks with a three-level example, GitHub setup (token scope: issues read and write on one repository; webhook URL, secret, events "Issues" and "Issue comments"; the `accepted` label; `/quote` and `/reason`), running without GitHub, boundaries, pricing, events, what is and is not sent to GitHub and to the AI, and what was not verified (list honestly: the live GitHub test if it was not run, browsers not tried). `docs/support-chat.md`: the new hook, tool, event, `PostNotice` and intake fields, and the upgrade note that `Migrate` must be run again. `CHANGELOG.md`: entries under `## [Unreleased]`. `example_test.go`: a compiling `Example` of the wiring.
- [ ] **Step 5: Commit** `test: request queue end to end; docs: request queue`.

---

## Decisions this plan makes beyond the spec

- `requests.Attach(svc)` in the spec is `(*Queue).Attach()` here, using `Config.Support`.
- A refused request is a row in a refusal log, not an item.
- `/quote` amounts are typed in major units (`/quote 500` is 500.00).
- The marker lookup lists recent issues instead of using GitHub search, which lags behind new issues.
- The item carries the remaining ladder; each source keeps its requester's full ladder for the price walk.
- A parked job does not block later jobs of the same item.
