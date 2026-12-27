# GoLaravel ⚡️

The fastest full-stack web framework in the world — pairing the developer ergonomics, elegance, and batteries-included architecture of **Laravel** with the compiled performance, zero-reflection execution, and multiplatform power of **Go** and **Flutter**.

---

## 🚀 Key Highlights & Architectural Pillars

| Component | Architecture | Performance & Capability |
|---|---|---|
| **View Engine** | **Templ** (`.templ`) | **25.6x faster** than standard `html/template` (44.8 ns/op, **0 B/op, 0 allocs/op**) |
| **HTTP Router** | Zero-alloc Radix Trie | **8.6 ns** static matching, **27.9 ns** deep param matching (**0 allocs/op**) |
| **ORM Layer** | **Ent** (entgo.io/ent) | 100% type-safe graph traversal with **zero runtime reflection** |
| **Presentation Flexibility** | **Hybrid Engine** | **Flutter** (Web/Mobile/Desktop) + **Templ** micro-SSR (Invoices, Receipts) + **Inertia.js** |
| **Multiplatform Client** | **Flutter** | Native Android, iOS, Windows, macOS, Linux, and Web |
| **IoC Container** | Generic-based DI | Type-safe resolution (`Resolve[T]`) at **24.5 ns/op, 0 allocs/op** |
| **JSON Engine** | SIMD/Fast JSON (`goccy/go-json`) | **2.2x faster** serialization with buffer streaming |
| **Auth & Security** | Multi-Guard Auth | JWT Bearer tokens, Session cookies, Argon2id & Bcrypt, Gates & Policies |
| **Validation** | Form Requests | Struct-level binding with Laravel-compatible **422 Unprocessable Entity** error bags |
| **Async Processing** | Queues & Workers | In-memory & Redis worker pools with automatic retries and dead-letter handling |
| **Task Scheduling** | Distributed In-Process Cron | Standard 5-field cron parser, atomic locking (`WithoutOverlapping`, `OnOneServer`), `schedule:run`, `schedule:work` |
| **Filesystem & Cache** | Flysystem & Cache Facades | Local disk, S3, Memory cache with automatic TTL eviction |
| **CLI Tool** | **Artisan for Go** | Project scaffolder (`artisan new`), generator suite, and lifecycle runners |

---

## 📊 Benchmark Results

Benchmarked on 12th Gen Intel Core i7-12700 (Linux amd64):

```text
BenchmarkRouter_ZeroAlloc_Matching-16      36,900,116    27.92 ns/op      0 B/op    0 allocs/op
BenchmarkTemplate_Templ-16                 25,088,866    44.83 ns/op      0 B/op    0 allocs/op
BenchmarkJSON_GoLaravel_Fast-16            12,140,564    99.63 ns/op    176 B/op    2 allocs/op
BenchmarkContainer_Resolve_Singleton-16    64,029,606    24.53 ns/op      0 B/op    0 allocs/op
BenchmarkGoLaravel_E2E_HTTP_Pipeline-16     5,567,833   215.50 ns/op    176 B/op    4 allocs/op
```

* **Zero Allocations**: Radix routing and `templ` rendering execute with **0 heap allocations**.
* **Sustained Throughput**: Over **4.6 million requests/second** on a single thread.

---

## 📦 Framework Packages

```text
golaravel/
├── pkg/
│   ├── golaravel/          # Application kernel & HTTP engine (sync.Pool context)
│   ├── container/          # Generic type-safe IoC container (Resolve[T])
│   ├── router/             # Zero-allocation Radix trie router (route groups, named routes)
│   ├── context/            # Pooled request context (c.JSON, c.Templ, c.Inertia, c.Param)
│   ├── view/               # Templ helpers (Blade-like @csrf, @method)
│   ├── flutter/            # Flutter Web static hosting with SPA fallback
│   ├── inertia/            # Full Inertia.js protocol adapter (React / Vue)
│   ├── auth/               # Multi-guard auth (JWT Bearer, session login & guard, Gates & Policies, password resets)
│   ├── hash/               # Password hashing (Argon2id, Bcrypt with work-factor upgrades)
│   ├── validation/         # Form requests with 422 JSON error bags
│   ├── queue/              # Concurrent background job queues & worker pools
│   ├── schedule/           # In-process fluent cron scheduler & distributed task runner
│   ├── events/             # Synchronous & asynchronous event dispatcher
│   ├── cache/              # Tagged cache engine, atomic locks; Memory, SQL & Redis stores with TTL
│   ├── redis/              # Small pooled Redis (RESP) client used by the session & cache stores
│   ├── storage/            # Multi-disk cloud filesystem (S3, MinIO, Local, SigV4 Presigned URLs)
│   ├── backup/             # PostgreSQL and upload backups, off-server copies, restore tests
│   ├── qrcode/             # QR codes as SVG, PNG or data: URIs (share links, pairing, TOTP)
│   ├── mail/               # Advanced Mailables, Templ view templates, async queueing & Preview Studio
│   ├── broadcast/          # Realtime WebSockets & SSE broadcasting with Ent hooks
│   ├── notification/       # Multi-channel notifications (Mail, DB, Broadcast, Slack, SMS)
│   ├── privacy/            # Multi-tenancy isolation scopes, soft deletes, and mixins
│   ├── session/            # Encrypted sessions (memory, file, cookie, SQL, Redis) linked to users, flash messages, CSRF tokens
│   ├── config/             # Multi-environment config loader (.env, typed getters)
│   ├── database/           # High-concurrency connection pools, Atlas migrations & Seeders
│   ├── http/               # Fluent outbound HTTP client & mocking engine (Http::fake)
│   ├── testing/            # Full-stack HTTP testing harness & assertion toolkit
│   ├── ratelimit/          # Sliding-window rate limiter & tiered throttling middleware
│   ├── telemetry/          # Prometheus metrics, OpenTelemetry W3C distributed tracing & health checks
│   └── artisan/            # Artisan command registry & generators
├── example/                # Full reference app (Ent ORM + Templ + Flutter Hybrid)
└── benchmarks/             # Micro and end-to-end benchmark suite
```

---

## ⚡ Quickstart

### 1. Interactive Project Creation
```bash
artisan new my-project
```
The interactive wizard prompts for:
- Presentation stack: Templ (Blade SSR), Inertia.js (React/Vue), Flutter, or **Hybrid (Flutter + Templ)**
- Target platforms (Web, Android, iOS, Windows, macOS, Linux)
- Database driver (SQLite, PostgreSQL, MySQL)

---

## 📖 Comprehensive Documentation

Explore the in-depth documentation guides in [`docs/`](./docs/):

- 🚀 **[Getting Started & Installation](./docs/installation.md)**
- ⚡ **[Routing & Controllers](./docs/routing-and-controllers.md)**
- 🗄️ **[Database & Ent ORM](./docs/database-and-ent.md)**
- 🔄 **[Database Migrations & Seeding (via Atlas)](./docs/migrations-and-seeding.md)**
- 🎲 **[Ent Model Factories & Faker Data Seeder](./docs/model-factories-and-faker.md)**
- 🛡️ **[Multi-Tenancy Privacy Scopes & Soft Deletes](./docs/multi-tenancy-and-soft-deletes.md)**
- 🎛️ **[Per-Tenant Features & Settings](./docs/tenant-features-and-settings.md)**
- 📴 **[Offline-First Sync (POS & Field Apps)](./docs/offline-sync.md)**
- 📴 **[Apps That Work Offline](./docs/offline-apps.md)**
- 🎨 **[Templating with Templ (Blade Equivalent)](./docs/templ-views.md)**
- 📱 **[Flutter Multiplatform & Hybrid Serving](./docs/flutter-multiplatform.md)**
- ⚛️ **[Inertia.js Protocol Adapter](./docs/inertia.md)**
- 🛡️ **[Validation & Form Requests](./docs/validation-and-form-requests.md)**
- 🔒 **[Authentication & Security](./docs/authentication-and-security.md)**
- 🔑 **[Socialite & OAuth2 Multi-Provider Authentication](./docs/socialite-oauth.md)**
- 🍪 **[Stateful Sessions & Flash Messages](./docs/stateful-sessions-and-flash.md)**
- ⏱️ **[Redis Queues, Priority Workers & Horizon Dashboard](./docs/queues-and-worker-dashboard.md)**
- 📅 **[Cron Scheduler & Distributed Task Runner](./docs/task-scheduling.md)**
- 📧 **[Advanced Mailables & Templ View Studio](./docs/mail-and-preview-studio.md)**
- 🛑 **[Sliding-Window Rate Limiter & Tiered Throttling](./docs/rate-limiting-and-throttling.md)**
- 📡 **[Realtime WebSockets & SSE Broadcasting](./docs/realtime-broadcasting.md)**
- 🔔 **[Multi-Channel Notifications Engine](./docs/notifications.md)**
- 💳 **[Payment Gateways & Gateway Plugins (Stripe, PayHere, OnePay, Tabby, Tamara, Whop)](./docs/payment-gateways.md)**
- 💸 **[Payouts (Stripe Connect, PayPal Payouts, Manual Transfers)](./docs/payouts.md)**
- 📒 **[Double-Entry Ledger](./docs/ledger.md)**
- 📚 **[Accounting: Journal, Bills & Reports](./docs/books.md)**
- 📇 **[Leads: Stages, Follow-ups & Offers](./docs/leads.md)**
- 🧾 **[Quotes and Invoices of a Small Business](./docs/sales.md)**
- 💸 **[Costs and Suppliers of a Small Business](./docs/costs.md)**
- 🏛️ **[Taxes of a Small Business](./docs/taxes.md)**
- 📣 **[Campaigns: Links & What They Bring](./docs/campaigns.md)**
- 🛬 **[Landing Pages with a Form](./docs/landing-pages.md)**
- 💬 **[Sales Kit: Messages with Links & Prices](./docs/sales-kit.md)**
- 💵 **[Salaries: Payslips, Advances & Contributions](./docs/payroll.md)**
- 🧾 **[Invoices & Credit Notes](./docs/invoices.md)**
- 📦 **[Outside Couriers](./docs/couriers.md)**
- 🔄 **[App Updates: Reload Messages & Required Versions](./docs/app-updates.md)**
- 💱 **[Money: Currencies & Daily Exchange Rates](./docs/money.md)**
- ⚡ **[Tagged Cache Engine & Atomic Locks](./docs/tagged-cache-and-locks.md)**
- ☁️ **[Cloud Filesystem (S3, MinIO, Local Disk) & Presigned URLs](./docs/cloud-storage-and-s3.md)**
- 💾 **[Database & File Backups](./docs/backups.md)**
- 🔳 **[QR Codes (SVG, PNG, data: URIs)](./docs/qr-codes.md)**
- 🌍 **[Custom Domains for Your Customers](./docs/custom-domains.md)**
- 🔎 **[Page Titles, Icons & Link Previews](./docs/seo.md)**
- 🤖 **[AI Connector: MCP Server](./docs/mcp.md)**
- 🧪 **[Full-Stack HTTP Testing Harness & Assertion Toolkit](./docs/testing.md)**
- 🌐 **[Fluent HTTP Client & Mocking Engine](./docs/fluent-http-client.md)**
- 📊 **[Prometheus, OpenTelemetry & Health Checks](./docs/telemetry-and-health-checks.md)**
- 🌐 **[Localization & Translation Guide](./docs/localization-and-translation.md)**
- 🛠️ **[Artisan CLI Reference](./docs/artisan-cli.md)**
- 📊 **[Performance Benchmarks](./docs/benchmarks.md)**

---

## 🛠 Artisan Commands
```bash
# Code generation
artisan generate            # Rebuild Ent ORM models & Templ views
artisan flutter:build       # Compile Flutter Web into client/build/web

# Scaffolding
artisan make:schema Post    # Create Ent database schema
artisan make:factory User   # Create Ent model factory
artisan make:seeder Users   # Create database seeder
artisan make:lang es        # Scaffold language translation dictionaries
artisan make:controller Post # Create controller
artisan make:auth            # Scaffold turnkey auth & TOTP 2FA controller
artisan make:oauth GitHub    # Scaffold OAuth2 social auth controller
artisan make:job SendMail   # Create async background job
artisan make:notification InvoicePaid # Create multi-channel notification
artisan make:mail Welcome [--view] # Create mailable with optional Templ view
artisan make:policy Post    # Create authorization policy
artisan make:scope Active   # Create global Ent query scope
artisan make:view posts     # Create Templ view
artisan make:middleware Auth# Create middleware
artisan make:limiter API    # Create named sliding-window rate limiter

# Server, Workers & Scheduler
artisan serve               # Start HTTP development server
artisan health              # Check system and subsystem health status
artisan queue:work          # Launch background queue worker pool
artisan queue:failed        # List failed jobs in Dead-Letter Queue (DLQ)
artisan queue:retry <id|all># Retry failed job(s) from DLQ
artisan queue:flush         # Flush all failed jobs from DLQ
artisan schedule:list       # List all registered scheduled tasks and next due times
artisan schedule:run        # Run scheduled tasks due right now (for server crontab)
artisan schedule:work       # Run in-process schedule worker daemon every minute
```
