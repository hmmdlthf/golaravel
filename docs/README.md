# GoLaravel Documentation 📖

Welcome to the official documentation for **GoLaravel** — the ultra-high-performance full-stack web framework that combines Laravel's developer ergonomics and architectural elegance with Go's compiled speed, zero-reflection execution, and multiplatform power.

---

## 📚 Table of Contents

1. **[Getting Started & Installation](./installation.md)**
   - System Prerequisites (Go, Templ, Flutter)
   - Installing the Artisan CLI
   - Creating Your First Project (`artisan new`)
   - Directory Structure Overview

2. **[Routing & Controllers](./routing-and-controllers.md)**
   - Zero-Allocation Radix Router
   - Route Groups & Prefixes
   - Route Parameters (`:id` and `{id}`)
   - Context Pooling (`sync.Pool`)
   - Middleware Pipeline

3. **[Database & Ent ORM](./database-and-ent.md)**
   - Declarative Schema-as-Code (`app/schema/`)
   - Running `artisan generate`
   - Type-Safe Graph Edge Traversal (`WithItems()`)
   - Atomic Transactions (`WithTx` / `client.Tx`)
   - High-Concurrency Connection Pooling

4. **[Database Migrations & Seeding (via Atlas)](./migrations-and-seeding.md)**
   - Declarative Atlas Migration Workflow (`atlas.hcl`)
   - Versioned Migrations (`artisan migrate`, `artisan migrate:diff`)
   - Migration Status & Rollbacks (`migrate:status`, `migrate:rollback`)
   - Hierarchical Database Seeding Engine (`artisan db:seed`, `make:seeder`)

5. **[Ent Model Factories & Faker Data Seeder (PRD §2.3)](./model-factories-and-faker.md)**
   - Compile-Time Generic Model Factories (`factory.New[TDef]()`)
   - High-Performance Zero-Dependency Faker Engine (`faker.Faker`)
   - Deterministic Seeded Generation for Reproducible Tests (`faker.Seed(12345)`)
   - Factory States (`.State`), Sequences (`.Sequence`), and Counts (`.Count`)
   - Direct Ent ORM Database Integration (`.Create`, `.CreateOne`) and In-Memory Stubs (`.Make`)
   - Scaffolder Command (`artisan make:factory <Name>`)

6. **[Multi-Tenancy Privacy Scopes & Soft Deletes (PRD §2.3)](./multi-tenancy-and-soft-deletes.md)**
   - Soft Delete Mixin & Interceptor (`withTrashed`, `onlyTrashed`, `forceDelete`)
   - Multi-Tenant Privacy Scopes & Automatic Injection
   - Modular HTTP Multi-Tenancy Middleware (Subdomain, Header, Param, JWT Claims)
   - Custom Global Query Scopes (`artisan make:scope`)

7. **[Templating with Templ (Blade Equivalent)](./templ-views.md)**
   - Why Templ Replaces Traditional Blade
   - Layout Components & Children
   - Blade-like Helpers (`@csrf`, `@method`)
   - Zero-Reflection Direct Stream Rendering

8. **[Flutter Multiplatform & Hybrid Serving](./flutter-multiplatform.md)**
   - Multiplatform Support (Web, Windows, macOS, Linux, iOS, Android)
   - Serving Flutter Web from GoLaravel (`flutter.ServeWeb`)
   - **The Hybrid Micro-SSR Pattern**: Instant zero-JS public invoice/receipt pages vs Flutter SPA
   - Walkthroughs in Flutter apps: `SupportGuide`, `GuideTarget`, `GuideNavigator` (named routes, go_router), guide and do-it mode

9. **[Inertia.js Protocol Adapter](./inertia.md)**
   - Modern Monoliths without REST/GraphQL boilerplate
   - `c.Inertia("Component", props)`
   - Asset Versioning & Conflict Resolution

10. **[Validation & Form Requests](./validation-and-form-requests.md)**
    - FormRequest Interface
    - Validation Rules (`Required`, `Email`, `MinLength`, etc.)
    - Laravel-Compatible **422 Unprocessable Entity** Error Bags

11. **[Authentication & Security](./authentication-and-security.md)**
    - JWT Bearer Tokens for Flutter & APIs
    - Password Hashing (Argon2id & Bcrypt)
    - Authorization Gates & Policies
    - Built-in Middlewares (CSRF, CORS, RateLimiter, SecureHeaders)
    - Signed, expiring links (`pkg/auth/signed`; see **[Signed URLs](./signed-urls.md)**)
    - JWT revocation, personal access tokens and logout everywhere (`pkg/auth/tokens`; see **[Access tokens](./access-tokens.md)**)
    - Keys, scopes and limits for an API you sell to customers (`pkg/apikeys`; see **[API keys](./api-keys.md)**)
    - Sign in as another user, session only (`pkg/auth/impersonate`; see **[Impersonation](./impersonation.md)**)
    - Password confirmation for sessions and tokens (`pkg/auth/confirm`; see **[Password confirmation](./password-confirmation.md)**)
    - Login, two-factor, reset and verification logic shared by JSON and HTML transports (`auth.Accounts`; see **[Accounts](./accounts.md)**)

12. **[Socialite & OAuth2 Multi-Provider Authentication (PRD §4.2)](./socialite-oauth.md)**
    - Multi-Provider Drivers (GitHub, Google, Discord, Generic OAuth2/OIDC)
    - Normalized User Profile Interface (`oauth.User` implements `auth.Authenticatable`)
    - Anti-CSRF State Validation (Encrypted Session or Secure Cookie)
    - Mobile & SPA PKCE (RFC 7636) and Stateless Mode for Flutter Clients
    - Route Mounting Helper (`Socialite.Mount`) & Generator (`artisan make:oauth <Provider>`)

13. **[Stateful Sessions & Flash Messages (PRD §3.3)](./stateful-sessions-and-flash.md)**
    - AES-256-GCM Encrypted Cookie Sessions
    - Storage Drivers (Cookie, Memory, File)
    - One-Request Flash Messages (`session.Flash`)
    - Session-Backed CSRF Verification (`VerifyCSRFToken`)

14. **[Sliding-Window Rate Limiting & Tiered Throttling (PRD §3.3)](./rate-limiting-and-throttling.md)**
    - Mathematically Exact Sliding-Window Log Counter (Nanosecond Precision)
    - Named Limiter Registry (`ratelimit.For("api", resolver)`)
    - Dynamic Tiered Throttling (Free, Pro, Enterprise, IP Partitioning)
    - Multi-Rule & Compound Limits (Per-Second Burst + Per-Minute Sustained)
    - Standard IETF/GitHub Rate Limit Headers (`X-RateLimit-*`, `Retry-After`)
    - Dual Storage Backends: High-Speed `MemoryStore` & Distributed `RedisStore` (ZSET)
    - Scaffolder Command (`artisan make:limiter <Name>`)

15. **[Redis Queue Driver, Priority Workers & Horizon Dashboard (PRD §6)](./queues-and-worker-dashboard.md)**
    - Pluggable Drivers (`MemoryDriver`, `RedisDriver` with pure Go RESP client)
    - Multi-Queue Priority Polling (`high` -> `default` -> `low`)
    - Job Extensions: `Queueable`, `Delayable`, `Retryable`, `Timeoutable`
    - Dead-Letter Queue (DLQ) & `FailedJobStore` (Memory & Redis Hashes)
    - Horizon-Equivalent Worker Dashboard Web UI & JSON APIs (`/queue/dashboard`)
    - Artisan CLI Queue Operations (`queue:work`, `queue:failed`, `queue:retry`, `queue:flush`)

16. **[Advanced In-Process Cron Scheduler & Distributed Task Runner (PRD §5.2)](./task-scheduling.md)**
    - Standard 5-Part Cron Parser with Lists, Ranges, and Steps (`ParseCron`, `Matches`, `Next`)
    - Fluent Timing Directives (`EveryMinute`, `HourlyAt`, `DailyAt`, `WeeklyOn`, `Between`, `Timezone`)
    - Concurrency & Multi-Server Controls (`WithoutOverlapping`, `OnOneServer`, `RunInBackground`)
    - Multi-Target Handlers (Closures, OS Commands `Exec`, Queued Jobs `Job`)
    - Lifecycle Callbacks & Conditionals (`When`, `Skip`, `Before`, `After`, `OnSuccess`, `OnFailure`)
    - Artisan Scheduler Suite (`schedule:list`, `schedule:run`, `schedule:work`)

17. **[Realtime WebSockets & SSE Broadcasting (PRD §5.3)](./realtime-broadcasting.md)**
    - Realtime Broadcasting Architecture (WebSockets vs SSE)
    - Live Ent Model Mutation Hooks (`EntMutationHook`)
    - Flutter and Browser Native Client Subscriptions

18. **[Advanced Mailables, Templ View Templates & Preview Studio (PRD §7)](./mail-and-preview-studio.md)**
    - Fluent Mailable Architecture (`mail.Mailable`, `mail.PendingMail`)
    - Type-Safe Templ Email Templates (`msg.View(ctx, component)`)
    - Asynchronous Queued & Delayed Email Delivery (`mail.Queue`, `mail.Later`)
    - RFC 2045/2046 MIME Compiler with File & In-Memory Attachments
    - Interactive Mail Preview Studio Web UI (`/mail/preview`, responsive simulator, isolated iframe)
    - Test Assertions & Mocking (`mail.Fake()`, `mail.AssertSent`, `mail.AssertSentCount`)
    - Artisan Mailable Generator (`artisan make:mail <Name> [--view]`)

19. **[Multi-Channel Notifications Engine (PRD §7)](./notifications.md)**
    - Unified Notification Delivery (Email, In-App Database, Broadcast, Slack, SMS)
    - Notifiable Recipients & On-Demand Routing
    - Asynchronous Queued Notifications (`ShouldQueue`)
    - Generator Command (`artisan make:notification`)

20. **[Payment Gateways & Gateway Plugins (pkg/payment)](./payment-gateways.md)**
    - One API for any gateway: checkout, verified webhooks, refunds, captures, payment history
    - Built-in Stripe, PayHere, OnePay, Tabby, Tamara, Whop and test gateway drivers
    - Encrypted per-gateway settings with a schema admin panels can render
    - Writing your own gateway plugin (`payment.Driver`)
    - [Wallets](./wallet.md): collect customers' money for shops and send it on
    - [Gateway accounts for shops](./merchants.md): apply, open, and put the keys on the shop's gateway
    - [Payouts](./payouts.md): Stripe Connect, PayPal Payouts, manual transfers, batches

21. **[Tagged Cache Engine & Atomic Locks (PRD §7)](./tagged-cache-and-locks.md)**
    - O(1) Tagged Cache Invalidation (`Cache.Tags(...)`)
    - Distributed & In-Process Atomic Locks (`Cache.Lock(...)`)
    - Automatic Lock Expiration & Auto-Release (`Lock.Get`, `Lock.Block`)

22. **[Cloud Filesystem & Presigned URLs (PRD §7)](./cloud-storage-and-s3.md)**
    - Multi-Disk Registry (`local`, `public`, `s3`, `minio`)
    - Zero-External-SDK AWS Signature Version 4 (SigV4) Engine
    - Time-Limited Presigned URLs (`TemporaryURL`, `PresignedPutURL`)
    - Direct Client Uploads & Multipart Form Helpers (`c.FormFile`, `c.SaveUploadedFile`)

23. **[HTTP Testing Harness & Assertion Toolkit (PRD §5)](./testing.md)**
    - Zero-Network Direct In-Memory Pipeline Execution (`app.Test(t)`)
    - Fluent Request Builder (`WithToken`, `WithJSON`, `WithForm`, `WithFile`)
    - Deep JSON Path, Predicate, and Error Bag Assertions
    - HTML & View Assertions (`AssertSee`, `AssertDontSee`, `AssertSeeInOrder`)

24. **[Fluent HTTP Client & Mocking Engine (PRD §7)](./fluent-http-client.md)**
    - Expressive Request Chaining (`WithToken`, `WithHeaders`, `Timeout`, `Retry`)
    - Automatic JSON, Form, and Multipart File (`Attach`) Uploads
    - Comprehensive Mocking Engine (`Http.Fake()`, Sequences, Wildcards)
    - Test Assertions (`AssertSent`, `AssertSentCount`, `AssertNothingSent`)

25. **[Prometheus, OpenTelemetry & Health Check Engine (PRD §9)](./telemetry-and-health-checks.md)**
    - Prometheus Metrics Exposition (`/metrics`) with Go Runtime Statistics
    - OpenTelemetry Distributed Tracing & W3C Trace Context Propagation (`traceparent`)
    - Multi-Subsystem Health Probes (`/health`, `/livez`, `/readyz`)
    - HTTP Observability Middlewares (`MetricsMiddleware`, `TraceMiddleware`)
    - Terminal Health Dashboard (`artisan health`)

26. **[Localization & Translation Guide (pkg/translation)](./localization-and-translation.md)**
    - JSON Dictionaries (`lang/{locale}/{group}.json` and `lang/{locale}.json`)
    - Laravel-Style Parameter Interpolation (`:name`, `:Name`, `:NAME`)
    - Pluralization / Choice (`apple|apples`, `{0}`, `[1,5]`)
    - Automated HTTP Localization Middleware (`Accept-Language`, Query, Cookie, Session)
    - Request Context Helpers (`c.Trans()`, `c.TransChoice()`, `c.GetLocale()`)
    - Scaffolder Command (`artisan make:lang <locale>`)

27. **[Artisan CLI Reference](./artisan-cli.md)**
    - Project Creation (`artisan new`)
    - Full-Stack CRUD Scaffolder (`artisan make:crud <Name>`) (PRD §8.2)
    - Database Migrations & Seeding (`migrate`, `migrate:diff`, `db:seed`, etc.)
    - Generator Commands (`make:crud`, `make:schema`, `make:controller`, `make:job`, `make:factory`, `make:seeder`, `make:lang`, `make:notification`, `make:limiter`, `make:scope`, etc.)
    - Build & Lifecycle Commands (`generate`, `flutter:build`, `serve`, `health`)

28. **[Performance & Benchmarks](./benchmarks.md)**
    - Zero-Allocation Architecture Methodology
    - Micro-benchmark Results vs Gin, Fiber, and Laravel Octane

29. **[Per-Tenant Features & Settings](./tenant-features-and-settings.md)**
   - Typed Features & Settings with Code Defaults (`features.Bool`, `Enum`, `Int`, `JSON`)
   - Per-Tenant Overrides, Validation & Fail-Closed Tenancy
   - `Require` Middleware & Inertia Shared Props
   - Caching, Request Memo & `Changed` Events
   - `features:*` Artisan Commands & `features.Fake` for Tests
   - Plans: `tenant override ?? plan value ?? default` (`features.NewPlans`, `features.Plans`)

30. **[Offline-First Sync](./offline-sync.md)**
   - Append-only outbox, idempotent push, paged pull and snapshots (`pkg/offline`)
   - Scaffolding synced entities (`artisan make:syncable`)
   - Conflict resolution with hybrid logical clocks, field-level LWW and counters
   - Per-device payload encryption, key rotation and device sign-out
   - Ledger compaction, TypeScript & Flutter clients, and the example offline POS
   - An app that opens offline, lists kept on the device, unsent work: [Apps That Work Offline](./offline-apps.md)

31. **[Double-Entry Ledger (pkg/ledger)](./ledger.md)**
   - Accounts, balanced transactions per currency, balances and statements
   - Idempotency keys, reversals, no-negative accounts safe under concurrency
   - Per-tenant books and the `ledgertest` store suite
   - Accounting on top of it: chart of accounts, journal, invoices, reports ([pkg/books](./books.md))
   - Leads: stages, follow-ups, offers, passing on ([pkg/leads](./leads.md))
   - Quotes and invoices of a small business ([pkg/sales](./sales.md))
   - Costs and suppliers of a small business ([pkg/costs](./costs.md))
   - Taxes of a small business and a file for its accountant ([pkg/taxes](./taxes.md))
   - Goals and commission for people who sell ([pkg/goals](./goals.md))
   - Day plan and leave of a small team ([pkg/planner](./planner.md))
   - Devices in stock and at customers, with warranties ([pkg/devices](./devices.md))
   - Contracts that repeat or are paid in stages, included hours, and licences with an end ([pkg/contracts](./contracts.md))
   - Quotation requests: asked, written, approved, accepted ([pkg/quotes](./quotes.md))
   - Approval stages by role, amount or discount ([pkg/approval](./approval.md))
   - Sales kit: messages with links and prices filled in ([pkg/saleskit](./sales-kit.md))
   - Training: short lessons with questions, and who finished them ([pkg/training](./training.md))
   - Campaigns: a link for each ad, and what it brought ([pkg/campaigns](./campaigns.md))
   - Landing pages: one page with a form ([pkg/landing](./landing-pages.md))
   - Salaries, advances, payslips, contributions and salary tax ([pkg/payroll](./payroll.md))

32. **[Invoices & Credit Notes (pkg/invoice)](./invoices.md)**
   - Issuers with gapless number sequences, tax (inclusive, exclusive, reverse charge)
   - Draft → open → paid / void / uncollectible, idempotent payments, credit notes
   - Events, templ HTML and Chrome PDF rendering, per-tenant issuers

33. **[AI Connector: MCP Server (pkg/mcp)](./mcp.md)**
   - Streamable HTTP + JSON-RPC 2.0, sessions (memory or Redis), SSE when the server must ask
   - Tools, resources and providers; scope, ability and plan checks per caller
   - Confirmation levels: by client, in chat (elicitation), in the panel (approval link)

34. **[AI Providers & Token Budgets (pkg/ai)](./ai.md)**
   - One `Provider` interface, a registry, and an Anthropic (Claude) driver
   - Tool calling, opaque provider blocks, and a scripted `Fake` for tests
   - Daily token budgets per tenant (memory and SQL), 200,000 tokens by default
   - [AI credits (pkg/ai/credits)](./ai-credits.md): sell AI use with a free monthly allowance and your own profit
   - [AI pictures (pkg/ai/images)](./ai-images.md): make pictures from words and photos, with Google's models or your own

35. **[AI Support Chat (pkg/support)](./support-chat.md)**
   - AI replies that record bugs and feature requests, or hand the chat to staff
   - SQL store, HTTP routes with live updates (`support.Mount`), chat widget (`support.Widget`)
   - Voice messages with an HTTP speech driver, limits, events and the knowledge base

36. **[Request Queue (pkg/requests)](./requests.md)**
   - Bugs and feature requests from the chat into a queue with an approval ladder and duplicate merging
   - GitHub issues (or the requests page) for the developer, chat notices in six languages, optional pricing
   - Worker and outbox, boundaries, `requests.Mount` routes and the requests page

37. **[Money (pkg/money)](./money.md)**
   - ISO 4217 currencies, conversion through US dollar rates, rounding modes and formatting
   - Daily rates from ExchangeRate-API's free feed, kept in a SQL table and served from memory

38. **[Guide and Do-It Mode (pkg/guide)](./guide.md)**
   - The support chat walks a user through the page they are on: dim, highlight, instruct; or fill the page for them and stop before anything that saves, sends or deletes
   - Screens, page markers, plan checks, what reaches the AI provider, the switch per panel
   - Walk store (memory and SQL), events and an action log, `guide.Mount` routes and the overlay
   - App clients (Flutter): a bearer-token mount for the app's walkthrough overlay

39. **[Custom Domains (pkg/customdomain)](./custom-domains.md)**
   - The DNS records a customer creates to use their own domain, and the check that they are in place

40. **[Sorting a List with Rules (pkg/sorting)](./sorting.md)**
   - Finds sizes, colours and amounts in names, groups what is the same, sets categories and brands
   - Rules as data: checked, readable, always the same result; `Apply` is the preview
   - `Proposer`: an AI writes the rules from a sample, in one to three calls

41. **[Page Titles, Icons & Link Previews (pkg/seo)](./seo.md)**
   - The head tags search engines and messaging apps read, and the picture of a link preview
   - One Flutter build under several brands

42. **[Panel Themes (pkg/paneltheme)](./panel-themes.md)**
   - How an admin panel looks, as plain data: colours, fonts, corners, spacing, light and dark
   - Ready-made themes, a check that keeps text readable, a small picture of any theme
   - `Write`: an AI makes a theme from a few words

43. **[Outside Couriers (pkg/courier)](./couriers.md)**
   - Book, label, track and cancel parcels; ask for a pickup
   - Koombiyo (Sri Lanka), and a stand-in server for tests

44. **[Website Visitors (pkg/visits)](./visits.md)**
   - Where people come from, what they look at and at which step they stop, without a third party
   - Funnels, form fields, goals from the server, and what is never recorded

45. **[Receipts and Tickets (pkg/printing)](./printing.md)**
   - One builder for the browser's print dialog and for printing without one, through TraySpool

46. **[Backups (pkg/backup)](./backups.md)**
   - A database and its uploads, on the server and off it, read back before they count
   - A daily job, a monitor, a real restore test, and how to restore

47. **[Confirming an Email First (pkg/pending)](./pending.md)**
   - Holds a sign-up or other request until the emailed link is confirmed

48. **[Print Designs (pkg/printdesign)](./print-designs.md)**
   - Users choose what a receipt, invoice or label shows, where, in which words and how big

49. **[Seals, Business Papers and Artwork (pkg/brandkit, pkg/artwork)](./brand-kit.md)**
   - Seals, stamps, business cards, letterheads and email signatures; print files in SVG, PNG and PDF with Sinhala, Tamil and Arabic text

50. **[App Updates (pkg/appupdate)](./app-updates.md)**
   - "A new version is ready" with a Reload button in web apps
   - Offered and required updates of installed apps

51. **[Shop Offers (pkg/offers)](./offers.md)**
   - Percent, amount, special price, "3 for 10.00", "buy 2, get 1 free"; everyone or members only
   - Dates, days and hours, with the window an offer is on; the best offer for a line

52. **[Access on Request (pkg/access)](./access.md)**
   - Accounts ask for a feature; you allow it, refuse it or take it back

53. **[Signing Documents (pkg/signing)](./signing.md)**
   - One page to read, print and sign: drawn, typed, or on paper with photos or a scan sent back
   - Rules per document, and what to keep as proof

54. **[Customers' Own Email Accounts (pkg/mailboxes)](./mailboxes.md)**
   - Each shop or partner sends from its own mailbox; the app's account helps out when there is none or it fails

55. **[One Gate for Every Notification (pkg/notification/center)](./notification-center.md)**
   - A table of notification types: who each one goes to, and on which channels
   - The bell with read and unread, people's own choices, and messages that are tried again

56. **[WhatsApp from Each Owner's Own Number (pkg/whatsapp)](./whatsapp.md)**
   - Owners connect their number like a payment gateway; Meta's Cloud API, with room for other providers
