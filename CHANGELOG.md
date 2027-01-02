# Changelog 🚀

All notable changes to the **GoLaravel** framework will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [Unreleased]

### Added

- **Letterheads for every document: `brandkit.Header`.** Logo, name, details, a label such as Proposal, a colour or a blend
  of two, a pale mark behind the text, page numbers and a small head from page 2. `Header.Sheet` puts it on a page that a
  browser prints, `DOCX` makes a Word file, and `signing.Document.Sheet` prints documents to sign on it. `artwork` has
  `Blend`, `Turn` and `Mix`. See [docs/brand-kit.md](docs/brand-kit.md).
- **Letters, resolutions and agreements with saved signatures and seals: `pkg/papers`.** People add their own signature
  and say what it may be put on; a rule for each kind of document says who signs, with which seals and when. Numbers,
  ready-made texts, a log of everything signed, and a check page behind a QR code. See [docs/papers.md](docs/papers.md).
- **`pkg/signing`**: more than one person signs for a side, seals are printed with them, and a document that is already
  signed can be printed to sign by hand.
- **`pkg/quotes`**: copy a quotation or start from a ready-made one (`Start`, `Keep`, `SaveReady`), texts above and below
  the prices, prices per month or year, extras the customer ticks, a drawn signature with the yes (`AcceptAs`), and the
  owner's signatures (`Options.Sign`). `Total` is what is paid once; `TotalEvery` has the rest.
- **Seals people already have**: `brandkit.PictureSeal` keeps an uploaded picture, with its white background cleared, and
  signatures can be a photo of one on paper (`signing.Ink`). Both use `imaging.ClearPaper`, which copes with shadows.
- **Customers send from their own email account: `pkg/mailboxes`.** Each owner types its mailbox once (Gmail, Microsoft 365,
  Zoho or any SMTP server) and messages with `mail.Message.Owner` go out from it. Without one, or when it stops working, the
  app's account sends them in the owner's name. See [docs/mailboxes.md](docs/mailboxes.md).
- `mail.SMTPDriver` signs in to servers that only take `AUTH LOGIN`, such as Microsoft 365. Its errors are `*mail.SMTPError`
  with the `Stage` that failed, `mail.NotAccepted` says whether sending again is safe, and `SMTPConfig.PublicOnly` refuses
  servers in private networks.
- **`pkg/customdomain` says what each domain opens**: the website, the admin panel or both (`Serves`), with `Areas` naming
  the paths of each. A customer can keep the website on one domain and the admin on another. See
  [docs/custom-domains.md](docs/custom-domains.md).
- **Contracts, included hours and licences: `pkg/contracts`.** Support plans and hosting that are invoiced every few months,
  projects paid in stages, hours that are included with more at a price, and the licences, domain names and certificates
  customers have until a day. The app makes the invoices (`Biller`). See [docs/contracts.md](docs/contracts.md).
- **Quotation requests: `pkg/quotes`.** For things without a price for everyone: a customer asks, people write the quotation,
  the ones who must approve it do, and the customer accepts it, says no or asks for a change. The app makes the order. See
  [docs/quotes.md](docs/quotes.md).
- **Approval stages: `pkg/approval`.** The owner chooses the stages, the roles that approve each one, and from which amount
  or discount it is needed. See [docs/approval.md](docs/approval.md).
- **`records.DB`**: a `records.SQLStore` can run in the app's own transaction, not only on a `*sql.DB`.
- **People sign documents: `pkg/signing`.** A page to read, print and sign an agreement or any other document: drawn on the
  screen, typed, or printed, signed by hand and sent back as photos or a scan. A rule per document says which ways are
  allowed. See [docs/signing.md](docs/signing.md).
- **AI changes a long text on request: `pkg/ai/revise`.** The owner says what to change; everything else stays as it is.
  See "Changing a long text on request" in [docs/ai.md](docs/ai.md).
- **Paper sizes for ordinary printers in `pkg/printing`.** `Papers` and `Sheet` are A4, A5, Letter and other sheets, with
  their page rule, margins and scale. `Roll.On` prints a receipt on a sheet. `printdesign.PaperOptions` lets users choose
  the paper of a document, and `Option.When` asks an option only when another one has a value. See
  [docs/printing.md](docs/printing.md).
- **Looks, languages and pages of one's own for `pkg/landing`.** `Page.Theme` picks one of six looks (`landing.Themes`),
  `Page.Parts` which parts are on the page and in which order, and `Page.Lang` its own words in English, Sinhala, Tamil or
  Arabic. `Page.About` and `Page.Photos` are new parts.
- **Landing pages made with any AI: `landing.Prompts` and `landing.Check`.** The prompts tell an AI what is true and which
  marks to write; `Check` reads the HTML it answers with, says in plain words what has to change, and gives a page without
  programs, forms or files from elsewhere, where `pkg/landing` puts the form, prices and phone number. See
  [docs/landing-pages.md](docs/landing-pages.md).
- **`pkg/campaigns` keeps an owner's own pages**: `AddOwn`, `Publish`, back to the ready-made page, `AllOwns` for staff,
  and `TakeDown` with a reason. A `Store` of your own needs `All` (`records.Lister`) for `AllOwns`.
- **Access that is given account by account: `pkg/access`.** An account asks for a feature, such as one that costs money, and
  the people who run the app allow it, refuse it or take it back. See [docs/access.md](docs/access.md).
- **`credits.Meter.BoughtBudget`** charges costly AI work, such as pictures, to bought credits only, never to the month's
  free ones, and refuses a call the account can't pay for. See [docs/ai-credits.md](docs/ai-credits.md).
- **`mail.SMTPDriver.Check`** connects and signs in to the mail server without sending anything.
- **The AI chat for visitors of public pages: `support.NewVisitorService` and `support.MountVisitors`.** People who are not
  signed in can ask the assistant on a landing page or an online store, and leave their contact details for a person. The owner of
  the page pays, never the visitor: each website names its budget, facts, rules and lookups. There are limits per visitor,
  internet address, website and conversation. See "Visitors of public pages" in [docs/support-chat.md](docs/support-chat.md).
- **The support chat shows the assistant at work, with a new look on web and Flutter.** It lists the steps, writes the
  answer out as it comes with a stop button, asks questions in a card on the web too, and has copy, ask again, earlier
  chats, a bigger window, dark mode and suggested questions (`WidgetProps.Hello`, `Intro`, `Suggestions`; the same on
  `SupportChat`). The routes stream to clients that ask with `Accept: text/event-stream`, and answer the others as before.
  `ai.Streamer` is for providers that can stream. See [docs/support-chat.md](docs/support-chat.md).
  - Before you update: the widget's markup and class names changed, so check CSS of your own that reaches into it. Its
    `--gl-support-*` variables stay, except `-ai-bg` and `-system-bg`. In Flutter, `SupportChat` has its own header and
    opens on a new or recent chat instead of the list, and a class that overrides `SupportClient.createTicket`,
    `sendMessage` or `sendVoice` needs the new `onProgress` and `abort` parameters.
- **Buy AI credits through any payment gateway: `pkg/ai/credits/packs`.** The customer pays for a pack with Stripe, PayHere,
  Whop or any other driver, and the credits are added once the payment is confirmed. See
  [docs/ai-credits.md](docs/ai-credits.md).
- **AI limits for accounts that don't pay: `credits.Config.Unpaid`**, for example tokens a day for staff and partners.
  `Meter.PaidBy` is the budget of work the app does for a customer at its own expense, and `Meter.ProviderFor` a provider
  for one account.
- **Devices a small business sells or lends: `pkg/devices`.** Printers, scanners and tills with their serial numbers: in
  stock, at which customer, in repair or gone, until when the supplier's and the customer's warranty run, and what happened
  to each. See [docs/devices.md](docs/devices.md).
- **Leads from a list: `leads.Match`** finds the same phone number or email address in a list of leads, and `Leads.Add`
  keeps what is known already as a note (`Lead.Log`).
- **Taxes of a small business: `pkg/taxes`.** VAT for each month or quarter, tax kept back from people it paid and tax its
  customers kept back, worked out from `pkg/books`, with the lists behind them and one file for the accountant.
  `costs.Payment.Held` and `sales.Payment.Held` say how much of a payment was kept back. See [docs/taxes.md](docs/taxes.md).
- **Lists for the EPF, ETF and tax office, and gratuity: `payroll.DueSheet`, `Returns`, `ReturnSheets` and `Leavings`.** See
  [docs/payroll.md](docs/payroll.md).
- **The day plan and leave of a small team: `pkg/planner`.** Tasks, visits and calls with a day, a time and who does them,
  that can come back every day, week or month, in one list with what other parts of the app know (`LeadFollowUps`). People
  ask for leave, days are counted by kind and year, and `payroll.Options.Unpaid` takes unpaid leave off the payslip. See
  [docs/planner.md](docs/planner.md).
- **Goals and commission for people who sell: `pkg/goals`.** A goal for each month, a commission per sale (an amount, a part
  of what it is worth, or both) and a bonus when the goal is reached. `WonLeads` takes the sales from `pkg/leads`, and
  `payroll.Options.Earned` puts what somebody earned on their payslip, each sale once. See [docs/goals.md](docs/goals.md).
- **Costs and suppliers of a small business: `pkg/costs`.** Costs paid at once, suppliers' bills with a due date and part
  payments, costs that come back every month, and employees' claims for what they paid themselves, all recorded in
  `pkg/books`. See [docs/costs.md](docs/costs.md).
- **Translate an app by its English text: `translation.Phrases`.** A dictionary per language with placeholders
  (`"Only {n} left"`). It translates one text (`Lookup`), JSON under the keys you name (`TranslateJSON`), a finished HTML page
  with its links and bold words (`TranslateHTML`) and a plain text email (`TranslateText`). `{num}` takes only digits, `{raw_…}` is
  put back untranslated, and `MissingHTML` lists what has no translation yet.
- **Receipts from right to left: `printing.Roll.In(locale, rtl, say)`** translates a roll's lines and mirrors its columns.
  Text with the style `AsIs` stays as it is.
- **Rows on roll paper: `printing.FlowScript`.** Labels and price cards print on whatever paper the dialog has, instead of
  one row on each sheet. See [docs/printing.md](docs/printing.md).
- **Quotes and invoices of a small business: `pkg/sales`.** A price list, quotes the customer answers on a page of their own,
  invoices with payments and credit notes, and invoices that come back every month or year, all recorded in `pkg/books`. See
  [docs/sales.md](docs/sales.md).
- **`invoice.Manager.UndoPayment` and `SetMeta`, `Invoice.TermsDays` and `Invoice.Compute`.** A payment typed by mistake can
  be taken back, and `books.SyncInvoice` follows. An invoice can give its own number of days to pay.
- **Whop payments: the `whop` driver.** One-off payments on Whop's checkout page, with signed webhooks, status lookup and
  full and partial refunds. The nightly *Payment sandboxes* workflow pays, declines and refunds for real in Whop's sandbox.
- **Whop: saved cards and subscriptions.** Save a card and charge it later, and run subscriptions as Whop memberships with
  free trials, pausing, price changes, retries and cancelling. The API key needs access to payment methods, members,
  memberships and products, and the webhook needs the `setup_intent.*` and `membership.*` events. Tested in the sandbox too.
- **Hold a charge to a saved card: `ChargeRequest.CaptureLater`.** Capture or release it later, on Stripe and Whop.
  See [docs/payment-gateways.md](docs/payment-gateways.md).
- **Subscriptions: free trials, pausing and plan changes.** `SubscriptionRequest.TrialDays`, `Manager.PauseSubscription`,
  `ResumeSubscription` and `ChangeSubscription` work on every subscription the app bills itself, and on gateway-run ones
  where the driver supports them.
- **Promo codes: `Manager.SavePromoCode`.** A percentage or an amount off, with limits on uses, customers, plans and dates.
  `CheckoutRequest.PromoCode` works with every gateway, and `SubscriptionRequest.PromoCode` on subscriptions billed to a
  saved card, and on those that Stripe and Whop run, for some periods or all. Run `SQLStore.Migrate` for the new tables. See
  [docs/payment-gateways.md](docs/payment-gateways.md#promo-codes).
- **Invoices by email: `Manager.SendInvoice`.** Stripe and Whop email the customer an invoice with a due date and a payment
  page, and it becomes an ordinary payment: paid by webhook, refundable, and voided with `Cancel`. Stripe's webhook needs
  the `invoice.voided` event too. See [docs/payment-gateways.md](docs/payment-gateways.md#invoices-by-email).
- **Disputes.** Chargebacks on Stripe and Whop are recorded with their deadline, and `Manager.RespondDispute` hands in the
  evidence and files, or `AcceptDispute` gives in. Early fraud warnings fire `dispute.alert`. Refunding money that a
  dispute holds or took is refused with `payment.ErrDisputed`. Run `SQLStore.Migrate` for the new `payment_disputes`
  table, and add the dispute events to the webhook. See [docs/payment-gateways.md](docs/payment-gateways.md#disputes).
- **Pay on your own page: `OnPage`.** Stripe's and Whop's form on a page of your app, for payments, saved cards and
  subscriptions, with `Manager.OnPageHTML`. Stripe needs the publishable key in its settings. See
  [docs/payment-gateways.md](docs/payment-gateways.md#the-form-on-your-own-page).
- **Whop's Resolution Center.** Customers' complaints to Whop are in the list of disputes, marked `AtGateway`. Refuse,
  accept, or ask the customer with `Manager.AskCustomer`. The webhook needs the `resolution_center_case.*` events.
- **Payment rules: `Manager.SavePaymentRule`.** Block payments, hold them for review or ask for 3-D Secure, on Whop. See
  [docs/payment-gateways.md](docs/payment-gateways.md#payment-rules).
- **Marketplaces: `CheckoutRequest.Split`.** A payment goes to a seller's payout account and you keep a fee, on Stripe and
  Whop. See [docs/payouts.md](docs/payouts.md#5-marketplaces-a-payment-for-a-seller).
- **Payouts through Whop.** Sellers get an account under yours, prove their identity on Whop's page, and are paid by
  transfer. Whop's second webhook, for sellers' accounts, has its own secret in the settings.
- **Campaigns: `pkg/campaigns`.** A link for each post, ad or leaflet, and what it brought: only numbers, nothing about
  who opened it. See [docs/campaigns.md](docs/campaigns.md).
- **Landing pages: `pkg/landing`.** One page with a form, prices and answers, without JavaScript or cookies. See
  [docs/landing-pages.md](docs/landing-pages.md).
- **Leads that come by themselves, and messages to many: `leads.Arrive`, `leads.Mail`.** Emails go out in the background
  with a limit a day, and never to someone who said no. See [docs/leads.md](docs/leads.md).
- **`visits.IsBot`** tells programs from people, and link previews made by WhatsApp are no longer counted as visits.
- **Support chat: `Service.PassOn` and `Service.SetAnswerer`.** A partner can answer its customers' tickets first and pass
  them on, and the user is told each time who answers. `escalated_reason` is now in the staff answers only, not in the
  user's, because it can hold a note between staff.
- **Training: `pkg/training`.** Short lessons with questions that are asked until they are answered right, and who finished
  which. See [docs/training.md](docs/training.md).
- **Sales messages: `pkg/saleskit`.** The messages an owner sells with, with placeholders such as `{link}` and `{price}`
  that are filled in when a message is used. See [docs/sales-kit.md](docs/sales-kit.md).
- **Price lists: `brandkit.PriceList`.** One A4 page with plans side by side, terms, contact and a QR code, in the colours
  of the business. See [docs/brand-kit.md](docs/brand-kit.md).
- **Pictures made by AI: `pkg/ai/images`**, from words and photos, with Google's Gemini image models in
  `pkg/ai/images/gemini` and a `Fake` for tests. `images.Charged` takes the price from an `ai.Budget`. New in credits:
  `Meter.Estimate`, the price of a call beforehand, and `Prices.With`. New in brandkit: `Ad.PicturePrompt`. See
  [docs/ai-images.md](docs/ai-images.md).
- **API keys for an API you sell: `pkg/apikeys`.** Keys of an account instead of a person, with scopes, a speed limit
  per key, a check of the account's plan on every request, and one JSON shape for lists and errors. See
  [docs/api-keys.md](docs/api-keys.md).
- **Shop offers: `pkg/offers`.** Percent or amount off, special prices, bundles and buy-some-get-some, for everyone or
  members only, always on or on a schedule of dates, days and hours. `Best` finds the offer that saves a buyer the most
  on a line, never below its lowest price. See [docs/offers.md](docs/offers.md).
- **Leads: `pkg/leads`.** Businesses that may become customers: stages from new to won or lost, notes, follow-up days with
  reminders that come once, offers, passing a lead on to another company, and closing it when they sign up. See
  [docs/leads.md](docs/leads.md).
- **`pkg/records`**: a table of small JSON records by owner, in which nobody's change is lost. `pkg/payroll` and
  `pkg/leads` keep theirs with it.
- **Salaries: `pkg/payroll`.** People with a salary per month or day, allowances and deductions, salary advances that are
  taken back by the next payslips, payslips as PDF, and what is owed on them to funds and the tax office. Payments go into
  `pkg/books` and can be undone. `SriLanka()` has the rules for EPF, ETF and APIT. See [docs/payroll.md](docs/payroll.md).
- **Apps tell their users when a new version is out** (`pkg/appupdate`, and `AppUpdateController` with `AppUpdateGate` in
  the Flutter client). A web app shows a bar with a Reload button while it is open. An installed app offers the new
  version and, below the minimum one, can't be used until it is updated. The message waits while the user has unfinished
  work (`hold()`, and open dialogs with `AppUpdateRouteObserver`). `AppNoticeBar` is the bar on its own, for other news.
  See [docs/app-updates.md](docs/app-updates.md).
- **`appupdate`**: rules for Windows, macOS and Linux and per app and platform (`till:android`), `LoadEnv` to read them
  from environment variables, and `QueryFrom`.
- **Seasonal looks: `paneltheme.Seasons`.** Seven decorations to put on top of a panel's theme for some days (New Year,
  Valentine's Day, Ramadan and Eid, Sinhala and Tamil New Year, Vesak, Deepavali, Christmas), with their usual days where
  they have fixed ones. See [docs/panel-themes.md](docs/panel-themes.md).
- **Seals and business papers: `pkg/brandkit`.** Company, secretary and director seals, address and Paid stamps, business
  cards (also ten on an A4), letterheads (PDF and Word), envelopes and email signatures, from plain designs kept as data.
- **Leaflets, posters and online posts: `brandkit.Ad`.** Three looks in A5, A4, A3 and the sizes of social posts,
  and banners, roll-up stands and billboards in any size with advice about words and photos, for products and offers, drawn
  from an item's photo, name, price and text (`Item.Text`), and prompts to make a picture or a design with another AI.
  `describe.Advertise` suggests the words. See [docs/brand-kit.md](docs/brand-kit.md).
- **Print files: `pkg/artwork`.** Shapes, pictures, QR codes and text in Latin, Sinhala, Tamil and Arabic letters, straight
  or around a circle, saved as SVG, PNG or PDF with bleed. See [docs/brand-kit.md](docs/brand-kit.md).
- **Print designs: `pkg/printdesign`.** Describe what a printed document can show, and users choose which details appear,
  where, in what order, in which words and how big, and add texts and QR codes of their own.
  See [docs/print-designs.md](docs/print-designs.md).
- **`money.Words`** writes an amount in words, for invoices and cheques.
- **Receipts and tickets: `pkg/printing`.** Build a receipt once with `NewRoll(80).Text(…).Pair(…)`; `HTML()` is a page of
  the paper's real size for the browser's print dialog, and holds the same receipt for TraySpool, which prints it without
  a dialog. `BridgeScript` lets other pages print through TraySpool. See [docs/printing.md](docs/printing.md).
- **Website visitors: `pkg/visits`.** Where people come from, what they look at and at which step of a funnel they stop,
  in the app's own database: a small script, a first-party cookie, goals from the server, and reports. No IP address and
  nothing typed in a form is recorded, and browsers that ask not to be tracked are left out. See
  [docs/visits.md](docs/visits.md).
- **Money a platform collects for others: `pkg/wallet`.** Customers pay into the platform's own gateway, each shop sees
  what is theirs (on hold, available, on the way), and the money is sent on when they ask, or daily, weekly or monthly.
  Refunds, fees, corrections, test money apart from real money, and no real money until someone records that the
  platform may hold it. See [docs/wallet.md](docs/wallet.md).
- **Gateway accounts opened for others: `pkg/payment/merchants`.** A shop applies, the platform opens the account at the
  provider (by hand, or by API through a `Provider`), and the keys go straight onto the shop's own gateway. See
  [docs/merchants.md](docs/merchants.md).
- **Payments**: `Manager.IssueGateway` saves a gateway whose keys the provider handed out for its owner.
- **Ledger**: `Transaction.Floor` refuses one posting that would take an account below a value.
- **Outside couriers: `pkg/courier`.** Book a parcel, print its label, ask for a pickup and read where it is and what the
  courier collected, through one `Courier` interface. `courier/koombiyo` is the first (Koombiyo Delivery, Sri Lanka),
  with its cities and districts, `courier.Guess` to find the city in an address, and `couriertest` to test without an
  account. See [docs/couriers.md](docs/couriers.md).
- **Requests that wait for an email confirmation: `pkg/pending`.** Holds a sign-up (or anything else) until its emailed
  link is confirmed, hands it to one caller only, and forgets it when done or expired. See [docs/pending.md](docs/pending.md).
- **Backups: `pkg/backup`.** Copies a PostgreSQL database and folders of uploads to a local folder and to any storage
  driver (S3, R2, MinIO), reads each backup back before it counts, and removes old ones but never the newest three.
  `Check` restores the newest backup into a test database. Commands in `pkg/backup/backupcmd`: `backup:run`,
  `backup:list -max-age 26h` for a monitor, and `backup:check`. See [docs/backups.md](docs/backups.md).
- **S3: `PutReader` streams a file** (any `io.ReadSeeker`) instead of holding it in memory.
- **Themes for admin panels and apps: `pkg/paneltheme`.** A look as plain data (colours for light and dark mode, side
  menu, top bar, fonts, corners, button shape, spacing), ten ready-made themes, `Readable` to keep text easy to read,
  `Picture` for a small preview, and `Write`, which has an AI make a theme from a description through any `ai.Provider`.
  See [docs/panel-themes.md](docs/panel-themes.md).
- **Accounting (`pkg/books`)**: a chart of accounts, a journal, money in and out, bills, transfers between accounts and
  currencies, closed periods, and reports (profit and loss, balance sheet, trial balance), per owner, on `pkg/ledger`.
  `SyncInvoice` records an invoice with its payments, credit notes, refunds and write-offs, for its seller or its
  buyer. See [docs/books.md](docs/books.md).
- **Ledger**: `TxQuery.Search`.
- **Page titles, icons and link previews: `pkg/seo`.** `seo.Page` writes the head tags that search engines, browser
  tabs and messaging apps read, `seo.Apply` puts them in a finished document (a theme's page, a build's index.html),
  and `seo.ShareImage` makes the 1200 × 630 JPEG of a link preview. See [docs/seo.md](docs/seo.md).
- **`flutter.Options.PageUsing` and `LoadingUsing`**: one Flutter build shows each host's own title, icon, link preview
  and loading screen. The loading screen now escapes its texts and drops unsafe colours.
- `imaging.Enlarge` scales a picture up, which `Resize` never does.
- **Payments customers report on an invoice: `pkg/invoice/proofs`.** They send the amount, the reference and photos or
  PDFs of the receipts, as often as they need for one invoice. Staff accept, which records the payment once, or reject
  with a reason. See [docs/invoices.md](docs/invoices.md).
- **Product descriptions with AI: `pkg/ai/describe`.** `describe.Write` turns a name, known facts and the owner's
  notes into a description, a search title and a search description, in any language, through any `ai.Provider`.
- **Prompts for product photos: `pkg/ai/photoprompt`.** Fills a designer's photo style, the shop's colours, the
  size and the product's description into one prompt to paste into an image AI. It calls no AI itself. `Style.Image` is an example picture to choose a style by.
- **Sorting a list with rules, `pkg/sorting`**: finds sizes, colours and amounts in names such as "Acid Tee Blk M",
  groups the names that are the same without them, and sets fields such as a category or brand. Rules are plain data:
  `Check` refuses bad ones and `Apply` only says what would happen. `Proposer` has an AI write them from a sample of
  the names in one to three calls. See [docs/sorting.md](docs/sorting.md).
- **AI credits (`pkg/ai/credits`)**: sell AI use. Records the real tokens and cost of every call, adds a profit you
  can change while the app runs, and charges the account's free monthly credits first, then the ones it bought.
  Works as an `ai.Budget` or an `ai.Provider`. See [docs/ai-credits.md](docs/ai-credits.md).
- **`ai.Budgets`**: several budgets as one.
- **`ai.Usage`** counts cached prompt tokens (`CacheReadTokens`, `CacheWriteTokens`), and the Anthropic driver fills
  them. `Total()` includes them, so daily token budgets now count them too.
- **Custom domains (`pkg/customdomain`)** for customers of multi-tenant apps: `Normalize` what they type, `Records` to
  create at their DNS provider (with the short host name it asks for, and address records for a domain without a
  subdomain), and `Check` them. See `docs/custom-domains.md`.
- **Support chat, ticks**: messages between a user and staff show one tick (sent), two (delivered) or two blue ones
  (seen), in the Flutter `SupportChat` and the web widget. New: `Ticket.Receipts`, `Ticket.MessageState`,
  `Service.MarkSeen`, the optional `ReceiptStore`, `POST /tickets/{id}/receipt` and the `receipts` event.
- **Support chat, questions with answers to choose**: the assistant asks with the new `ask_user` tool, and the
  Flutter `SupportChat` shows the questions one by one with answers to tap. Messages carry `intro` and `questions`.
- **Support chat, the user's requests**: `GET /requests`, `Service.SetUserRequests`, and a "Requests" tab in
  `SupportChat` that shows how far each bug report or feature request is. The request queue fills it by itself.
- **Requests**: a new state `in_progress`, reached when the issue is assigned or has the label `in progress`
  (`Config.InProgressLabel`), or with `Queue.Start` and `POST /items/{id}/start` without a tracker.
- **Guide**: the assistant knows which screens the app has and reads what is on one with `screen_details`
  (`guide.Config.Details`), so it no longer asks the user what the app already shows.

- **Flutter web, `flutter.Options.FS`**: `ServeWeb` serves a build compiled into the binary (`embed.FS`) like one on disk.
- **Flutter web, `AppLoading`** (Flutter package): `hold()` keeps the page's loading screen after the app's first frame
  until `release()`, for apps that still fetch their data then.
- **Apps that work offline.** `flutter.Options.Offline` lets a Flutter web app open when the server can't be reached.
  `pkg/mirror` with the Dart `Mirror` keeps a searchable copy of a server list on the device and fetches only what
  changed. The Dart `Outbox` keeps what could not be sent until the server has it, and `OfflineStore` is the storage
  under both (IndexedDB on the web, files elsewhere). See [docs/offline-apps.md](docs/offline-apps.md).

### Fixed

- **A payment sandbox that is down no longer looks like refused keys.** `paymenttest.Sandbox` skips the test on a timeout,
  a gateway error such as 522 or the provider's own "temporarily unavailable" page, with a warning on the workflow run. Refused keys and checkouts still fail.
  `paymenttest.Unreachable` tells the two apart.
- `pkg/signing`: a document keeps its own writing direction. An English one on an Arabic page had its full stops and numbers at
  the wrong end.
- `mail.SMTPDriver.Send` no longer reports a failure when the server took the message and then closed the connection early.
- **Pages with `flutter.Options.Offline` reloaded by themselves from the second visit on**, without end with two tabs open on a
  slow connection. `ServeWeb` renamed `serviceWorkerSettings` in Flutter's loader as well as in the page's call to it, so
  Flutter's own service worker still replaced the offline worker and reloaded the open pages.
- **Bold words in the support chat.** The assistant's answers showed `**bold**` with the stars; the widget now shows the
  words in bold. The rest of an answer is still plain text.
- **Stripe: refunding a period of a subscription that Stripe runs** failed, because the driver looked for a checkout
  instead of the period's invoice. Syncing one failed too.
- **Payments: searching payments, saved cards, subscriptions and payouts failed on MySQL** with a syntax error. It works now.
- **Subscriptions billed by the app no longer charge a period twice** when the gateway takes more than an hour to say how
  a charge went, and count a charge that is confirmed later.
- **`appupdate`**: a web app that already runs the newest build is no longer told `force_update`; the rule for a
  platform is found when there is also a `default` one; a minimum version is enforced without a latest version, and for
  clients that send a build number.
- **Payments**: the page that posts a customer to a gateway now names the site it comes from (`strict-origin`), without
  the payment's address. PayHere refuses checkouts that don't come from an approved domain.
- **Payments**: a gateway without a connection test for the keys given (PayHere without a business app) can go live
  without skipping a step of the checklist.
- **Ledger: a `Statement` from the beginning (zero `from`)** started with the closing balance instead of zero, so its
  running balance was wrong.
- **Flutter web: no empty page while the app loads.** The loading screen left after 3.5 seconds, ready or not. It now
  stays until the app's first frame, and offers a Reload link when the app cannot be downloaded or takes 45 seconds.
- **Flutter web: reloads no longer download the whole app.** `ServeWeb` sent the build uncompressed and forbade
  browsers to keep it. It now compresses code and fonts, asks for `main.dart.js` by its content hash (kept for good)
  and checks the other files with an ETag. `index.html` is still never cached.

### Changed

- **Support chat**: one message may take up to six provider calls instead of four.
- **Support chat**: `SQLStore` reads four new columns of `support_tickets`. `Migrate` adds them; if you create the
  tables yourself, add them first (see "Sent, delivered and seen" in `docs/support-chat.md`).
- Your own `requests.Store` needs the new method `Reader.UserSources`.
- **PayHere sandbox check**: `paymenttest.Sandbox` now submits checkout forms to the provider as a page on
  `PAYMENT_SANDBOX_<DRIVER>_ORIGIN` (default `http://localhost`) and fails when it answers with an error page.
  Before, a wrong merchant secret or domain passed. `paymenttest.SubmitForm` does the same for your own drivers.

### Fixed

- **Support chat**: "A person from the support team will answer here" is now a message stored at the hand-off. The
  Flutter chat used to draw it under all messages, so a staff reply showed above it and looked as if it never came.
- **Flutter `SupportChat`**: Shift+Enter starts a new line instead of sending the message.
- **PayHere without a business app**: *Test connection* now returns `payment.ErrNotSupported` instead of a plain
  error, so the sandbox check runs with only a merchant ID and secret.

---

## [v1.45.0] - 2026-12-22

### Changed

- **Breaking: the module path is now `github.com/hmmdlthf/golaravel`.** The old path,
  `github.com/golaravel/golaravel`, was never published, so `go install` and `go get` could not find it.
  To upgrade an app, replace the old path with the new one in every import, remove the `replace` line for the
  old path from `go.mod`, and run `go get github.com/hmmdlthf/golaravel@latest`. Packages the app uses that
  import the old path must move first. Apps that stay on v1.44.0 or earlier keep working with their `replace` line.

### Fixed

- **`artisan new`**: projects build outside a checkout of the framework. `go.mod` requires the release
  `artisan` was installed from instead of `../`, and `main.go` no longer has unused imports. Run `go mod tidy` after
  `artisan generate`.

---

## [v1.44.0] - 2026-12-22

### Added

- **`pkg/auth` `Accounts`** (`NewAccounts`, `AccountsConfig`): the login, two-factor, registration, password
  reset, password change and email verification decisions without HTTP, with typed outcomes (`LoginOutcome`)
  and errors, shared by the JSON `WorkflowController` and server-rendered pages. Ends the user's older JWTs,
  personal access tokens and sessions when a credential changes (`ErrRevocationFailed` when that fails
  after the change was applied). `ConfirmTwoFactorWithRecovery` also returns the stored recovery codes.
  `WorkflowController.Accounts()` exposes the service. See `docs/accounts.md`.
- **`pkg/auth`**: `WorkflowController.JWT()` returns the controller's `JWTManager`. Revocation only takes
  effect on managers that called `RevokedUsingErr(revocations.Check)`; documented.
- **`pkg/auth` `Throttle`** (`NewThrottle`, `WithIPLimit`, `ErrThrottleStore`): one place for the login,
  two-factor and reset-email limits (same defaults and variables as before), counted atomically before the
  check, reset on success, fail closed when the limiter store fails.
- **`pkg/auth` `WorkflowController`**: `POST /auth/change-password` (`current_password`, `password`);
  `WorkflowConfig.Throttle`, `PersonalTokens` and `Sessions`; `WorkflowCallbacks.FindByLogin`. The 2FA
  confirm, 2FA disable and change-password answers carry a fresh `token`; callers behind a session guard get a
  new session instead.
- **`pkg/auth/confirm`**: password confirmation (`Confirm`, `Require`, `RegisterRoute`) for sessions and for JWT or
  access-token clients via a bound, expiring proof in `X-Password-Confirmation`; every attempt is throttled per
  user until a correct password resets it. `Require` can gate the token bulk routes via `RouteConfig.Confirm`
  (`DELETE /auth/tokens`, `POST /auth/logout-everywhere`). See `docs/password-confirmation.md`.
- **`pkg/auth/signed`**: tamper-proof, expiring links (`Signer`, `Sign`, `URL`, `Verify`, `SignDetached`,
  `VerifyDetached`), purpose-bound, with key rotation and optional single use (`WithUsed`). See
  `docs/signed-urls.md`.
- **`pkg/auth/tokens`**: JWT revocation (`Revocations`, memory and SQL `RevocationStore`) behind the new
  `auth.Revoker` interface and `JWTManager.RevokedUsingErr` (a failing check rejects the token). Personal
  access tokens (`Issuer`, `Store` memory and SQL, `Guard`, `Current`, `Can`, `Require`) with abilities, and
  optional routes (`RegisterRoutes`: list, create, revoke one, revoke all, `POST /auth/logout-everywhere`)
  with a per-user cap of live tokens (default 50). See `docs/access-tokens.md`.
- **`pkg/auth/impersonate`**: session-only "sign in as" (`Manager.Start`, `Leave`, `ImpersonatorID`,
  `BlockWhileImpersonating`): no nesting, no self, `Can` required, session id regenerated, `OnChange` for audit.
  See `docs/impersonation.md`.

### Changed

- **`pkg/auth`**: `WorkflowController` is now a thin adapter over `Accounts`; routes, JSON shapes and status
  codes are unchanged for legitimate flows. The duplicated login, 2FA, reset and verification code and the
  helpers only it used are removed (nothing exported is removed).
- **`pkg/auth`**: `WorkflowController.Logout` revokes the caller's JWT when `WorkflowConfig.Revoker` is set; with
  none it behaves as before (revocation is opt-in: without a store logout revokes nothing).
- **`pkg/auth`**: `EmailVerificationBroker` signs new verification links with `signed` under the purpose
  `verify-email`. The URL keeps its `id`, `hash`, `expires` and `signature` parameters and the public methods
  are unchanged. Links emailed before the upgrade still verify through the legacy check. With an empty secret
  the legacy check is refused (an empty HMAC key is forgeable).
- **`pkg/auth`**: password reset finish answers the same `422` for a wrong token, an unknown address and a
  vanished user (it answered `404 User not found` for the last). Verification links answer one `403` for every
  invalid case; extra tracking parameters are ignored, but a repeated known parameter or a changed email
  address invalidates a link, and an `AppURL` with a query now yields a valid link. 2FA confirm
  uses the secret issued by enable (kept in process memory for 15 minutes); the recovery codes shown at enable
  are the ones stored. Missing callbacks (`CreateUser`, `UpdatePassword`, `EnableTwoFactor`,
  `MarkEmailVerified`) answer `500` instead of pretending success; forgot-password with no lookup callback
  is a `500` (it used to mail any address); an empty `SecretKey` makes the verification mail a `500`.
  Enable needs `FindByID`. The challenge endpoint answers `401 "Two-factor challenge token expired or
  invalid"` when the user is gone or 2FA was turned off, its `code` falls back to a recovery code (trimmed)
  and a success resets the 2FA counter. Disable refuses a code proof when the stored secret is empty. On a
  revocation failure during 2FA confirm the `500` body includes `recovery_codes`.
- **`pkg/auth`**: clients must adopt the `token` returned by 2FA confirm/disable and change-password (older
  tokens are revoked when a Revoker or access tokens are configured).

### Security

- **`pkg/auth`**: credential-change handlers (2FA confirm and disable, change-password) no longer mint a JWT
  for a caller on a personal access token; the answer is `access_token_revoked: true` and the caller logs in
  again. Before, an ability-limited token could walk away with a full 24 hour JWT.
- **`pkg/auth/tokens`**: 401 and 403 answers of `Require`, the routes and logout-everywhere now carry
  `Content-Type: application/json` (they were `text/plain`). `POST /auth/logout-everywhere` ends sessions
  first (a session failure changes nothing) and skips a driver that cannot end sessions by user.
- Recommendation: gate two-factor enable/confirm and token creation with `confirm.Require`.
- **`pkg/auth`**: the rate limiter fails closed. If the rate-limit store errors, login, the 2FA challenge,
  2FA disable and the reset-email request answer `503` instead of letting the attempt through.
- **`pkg/auth`**: every guess is counted before it is checked (atomic `Hit`), and a successful login resets
  the login counter.
- **`pkg/auth`**: `POST /auth/two-factor/enable` answers `409` while 2FA is on (`ErrTwoFactorAlreadyEnabled`);
  replacing a secret needs the password or a current code first. Disabling needs the password or a current
  code; recovery codes do not count.
- **`pkg/auth`**: changing a password, resetting it, or enabling or disabling 2FA ends the user's older JWTs,
  personal access tokens and sessions, the caller's own included, then issues the caller a fresh token or
  session. If ending them fails the answer is a `500` saying the change was applied.
- **`pkg/auth`**: password reset no longer reveals whether an address has an account (see Changed).

### Deprecated

- **`pkg/auth`**: the legacy HMAC email verification link signature (`id|hash|expires`), still accepted so
  links emailed before the upgrade verify. It will be removed no earlier than the next major version.

### Upgrade notes

- No exported name is removed or changes signature, and nothing in the database has to change. The new SQL
  stores (`tokens.NewSQLStore`, `tokens.NewSQLRevocationStore`) are optional; run their `Migrate` if you use them.
- Apps that mount `WorkflowController`: set the callbacks for every route you serve and a non-empty
  `SecretKey`. A missing one now answers `500` where it used to look like success.
- Clients must handle `503` when the rate-limit store is down, `409` from two-factor enable while 2FA is on,
  and store the `token` returned by 2FA confirm, 2FA disable and change-password.
- Ending older credentials is opt-in: set `WorkflowConfig.Revoker`, `PersonalTokens` and `Sessions`. Call
  `RevokedUsingErr(revocations.Check)` on every other `JWTManager` that verifies tokens.
- Several instances: see "What runs in process memory" in `docs/accounts.md` before relying on 2FA setup and
  one-time codes across instances.

---

## [v1.43.0] - 2026-12-14

### Added

- **`pkg/support`**: `GET {prefix}/config` (signed-in users) answers the mount's limits and whether voice notes
  are accepted: `{"max_message_len", "max_recording_bytes", "max_recording_seconds", "voice"}`, with
  `Cache-Control: private, no-store`. For app clients that check before sending.
- **`pkg/support`**: `Options.SkipBroadcast`. A `Mount` with it serves the routes but does not send the
  service's events to `Hub`; set it on every mount after the first for one service, such as a second,
  CSRF-free mount for bearer-token apps (see "App clients (Flutter)" in `docs/support-chat.md`).
- **`pkg/support`**: `Service.VoiceAvailable()` reports whether a speech processor that can transcribe is set
  (the default processor counts only with a custom handler).
- **`clients/flutter`**: `SupportChat`, a drop-in support chat widget (ticket list, thread, composer, voice
  notes; `en`, `si`, `ta`, `ar` right to left, `es`, `de`), and `SupportClient`, the UI-free client of
  `support.Mount`'s user routes with the app's bearer headers, live updates over server-sent events with
  reconnect (polling on the web) and `SupportChatController` for custom UIs. See "Support chat" in
  `docs/flutter-multiplatform.md`. The new `si`, `ta`, `ar`, `es` and `de` strings not copied from the web
  widget are not yet reviewed by native speakers.
- **`pkg/support/internal/e2eserver`**: a test fixture serving the support chat for the Flutter client's
  end-to-end test (`clients/flutter/test/support_e2e_test.dart`, run with `GOLARAVEL_E2E=1`).
- **`clients/flutter`**: guide and do-it mode for Flutter apps, on Android, iOS, desktop and the web.
  `SupportGuide` (in `MaterialApp.builder`) takes up the user's walk and the walks the chat's answers start,
  and draws the overlay over every route; `GuideTarget.text`, `.choice`, `.checkbox`, `.button`, `.link` and
  `.custom` mark controls, and `GuideStatus` the result message; a `GuideNavigator` gives the app's route
  path (`GuideRouteObserver` for named routes; a go_router recipe in the docs). A button is a commit unless
  `safe: true`, a link only with `commit: true`, and do-it presses a commit only after the user's tap on
  "Press it"; private, obscured and custom controls are never read or written. `GuideClient` is the UI-free
  client of `guide.Mount`'s routes. A `guide.Screen.Path` is the app's route path; the guide needs a
  bearer-only second mount. See "Walkthroughs" in `docs/flutter-multiplatform.md` and "App clients
  (Flutter)" in `docs/guide.md`.
- **`pkg/support/internal/e2eserver`**: the fixture also serves the guide (`/api/support/guide`, two screens)
  with a scripted chat and planner (`POST /test/chat-script`, `POST /test/plan-script`), for
  `clients/flutter/test/guide_e2e_test.dart`.
- **`pkg/broadcast`**: `Options.AuthorizeErr`, an `Authorize` that can also fail. An error answers SSE with
  503 `{"error":"unavailable"}` and refuses a WebSocket subscription with `"unavailable"`, so clients retry
  instead of treating an outage as a refusal.

### Fixed

- **`pkg/support`**: a store error while loading a ticket answered 404 (and 403 on `/events`), so app clients
  stopped live updates on a passing database error. Only a missing ticket, or one the caller may not see, is
  404/403 now; other errors are 500, or 503 on `/events`.

### Changed

- **`clients/flutter`**: requires `http` 1.5 or later (to abort the live-updates request).
- **`clients/flutter`**: `SendResult.walk` is a `SupportWalk?` (the walk the answer started or continued:
  `id`, `rev`, `screen`, `title`, `path`, `mode`, `state`) instead of a `bool`. With a `SupportGuide`
  attached, the chat no longer shows its "works in the web app" line.

---

## [v1.42.0] - 2026-12-14

### Added

- **`pkg/guide`**: guide and do-it mode for the support chat. The assistant finds a screen of your app and
  starts a walk; a script in the page dims the rest, highlights one marked control at a time and says
  what to do. In do-it mode, which the user asks for, the page fills the fields itself and stops in front
  of anything that saves, sends, pays or deletes: the user presses that button. See
  [Guide and Do-It Mode](docs/guide.md).
  - `guide.New` and `guide.Config` (screens, `CanOpen`, `Switch` per panel: all, guide only or off, the
    provider, the budget, `OnEvent`); `guide.Mount` (`GET /walk`, `POST /walks/{id}/plan`, `/actions`,
    `/mode` and `/end`, and the overlay's `guide.js` and `guide.css`), rate limited, with one 404 for a
    walk that is not the caller's, unknown, ended or switched off. The POST routes need the app's CSRF
    token like the chat's.
  - Pages mark controls with `data-guide="key"` (and `data-guide-kind`, `data-guide-label`,
    `data-guide-safe`, `data-guide-commit`, `data-guide-private`, `data-guide-status`). A button is a
    commit unless marked safe, a link is navigation unless marked commit, and do-it presses a commit only
    after the user's own click on "Press it". Private controls (password, file, payment and one-time-code
    fields) and `custom` controls are never written; the user does them.
  - A plan from the AI is checked before it is returned (exact keys, the verb fits the kind, values are
    one of the choices, at most 20 steps); a plan that fails gets one retry, then the walk ends as stuck.
    The planner gets the goal, the user's values, the screen's title and about text, control keys, kinds,
    labels, choices, flags, done keys and the marked status text; never the page path, a typed page
    value, the tenant, the user key, a name, an email or a ticket ID.
  - `guide.NewMemoryStore` and `guide.NewSQLStore` (SQLite, MySQL, PostgreSQL; tables `guide_walks`,
    `guide_actions` and `guide_lock`, `Migrate` safe to run twice), `guidetest.RunStoreContract` and
    `guidetest.RunChatToWalk`.
  - Events `WalkStartedEvent`, `WalkEndedEvent` and `ActionEvent` (and `support.ErrorEvent` with Op
    `http` for a route's 500), and an action log of fixed words and control keys, never a value. The log is reported by the browser: a record, not a security control.
  - The overlay's texts and the chat notices exist in `en`, `si`, `ta`, `ar`, `es` and `de`.
  - `go run ./pkg/guide/browsertest` and `node pkg/guide/browsertest/check.js` run a browser check of
    the overlay (59 checks; Node 22 or newer and Chrome; local, not part of CI).
- **`pkg/support`**, for the guide (non-breaking):
  - `Service.SetGuide(g)` with the `support.Guide` interface, the tools `find_screen`, `start_walk` and
    `continue_walk` (offered only when a guide is set and enabled for the ticket), and the active walk
    under a `walk` key in the answers of the create, message and voice routes. `pkg/support` does not
    import `pkg/guide`.
  - `Service.BudgetKey(ticket)`.
  - `support.WidgetProps.Guide`: the guide routes' prefix, rendered as `data-guide-endpoint`; the widget
    then loads the overlay. Without it the widget is unchanged.
- Docs: [Guide and Do-It Mode](docs/guide.md); [AI Support Chat](docs/support-chat.md) covers `SetGuide`,
  the tools and `WidgetProps.Guide`.

### Notes

- The overlay was exercised in headless Chrome only (no Firefox, no Safari). Script-driven (custom)
  controls are guide-only. Screens with parameters in the path are not registered screens. Several tabs
  share a walk's 8 plans. Back and forward and slow submits rely on `beforeunload` and `pagehide`, which
  iOS Safari does not always fire. The Sinhala, Tamil, Arabic, Spanish and German texts were not reviewed
  by native speakers. MySQL and PostgreSQL run only in CI, not locally.

---

## [v1.41.0] - 2026-12-13

### Added

- **`pkg/money`**: currencies, conversion and daily exchange rates. See [Money](docs/money.md).
  - `Lookup` over the active ISO 4217 currencies (code, symbol, decimals: JPY 0, KWD 3).
  - `Rates` (units per US dollar and when they were published), `Convert` through the US dollar cross
    rate (false when a rate is missing or not positive) and `Fresh`.
  - `Round` with `none`, `whole` and `99` (up to the next .99; whole units for currencies without
    cents) and `Format` (`USD 1,234.50`, `JPY 1,234`, `KWD 1.235`).
  - `NewOpenERAPI`, a provider for ExchangeRate-API's keyless daily feed; a bad answer (HTTP error,
    `"result":"error"`, another base, no USD, any zero or negative rate, fewer than 10 rates) is refused
    whole. Its terms require the credit "Rates by ExchangeRate-API".
  - `SQLStore` (one table, upserted; `Migrate` for apps without their own migrations) and `Syncer`,
    which serves the snapshot from memory, keeps the old rates when a fetch fails, retries an hour
    later, and syncs daily (`Start`, which waits for the network only when nothing is stored).

---

## [v1.40.0] - 2026-12-13

### Added

- **`pkg/requests`**: a queue for the bugs and feature requests the support chat records. See
  [Request Queue](docs/requests.md).
  - A feature climbs an approval ladder your `Config.Ladder` hook returns (stages with a name and a
    tenant); a bug goes straight to the developer. Each stage approves or rejects with a reason, and
    the requester is told in their own chat, in `en`, `si`, `ta`, `ar`, `es` or `de`.
  - Every state change is one transaction that also writes outbox jobs. A worker (`Queue.Run`, or
    `Queue.Work` for tests) sends the notices, runs the duplicate check and calls the tracker, with
    retries and parked jobs the developer can retry. The app must start it.
  - Duplicates are merged: keyword candidates, then one AI question over summaries and details only.
    A person can merge by hand.
  - `requests.Tracker` and a GitHub driver in `pkg/requests/github`: issues are created, labelled,
    commented on and closed, and the issue decides the item (closed as completed is done, closed as not
    planned is rejected, label `accepted` is accepted, reopened is back with the developer). Webhooks
    are checked by signature and answer 202, except 401 `bad_signature` for a call that is not signed
    and 413 `body_too_large` for one that is too large; exclude the webhook path from
    `middleware.CSRF`. `Queue.Sync` is the scheduled fallback (90 days for items at the developer, 7
    days for done or rejected ones). `/reason` and `/quote` count only from owners, members and
    collaborators.
  - Without a tracker, the developer accepts, finishes, rejects or reopens on the requests page.
  - Text sent to GitHub is neutralised (`@`, `#12`, `GH-12`, URLs, `www.` and markdown links are
    broken, HTML comments removed). Tenant and user names or IDs, original words and recordings are
    never sent to GitHub or to the duplicate check.
  - Boundaries: the developer's allowed and refused rules go to the chat's AI, and a refused request
    is logged, never queued.
  - Pricing, off by default: `/quote <amount>` (major units) or `/quote free` starts a walk down each
    requester's ladder where a level passes the price down, pays, or declines. Nothing is charged.
    Routes only, no screens in this release. `requests.PriceOfferedEvent` tells the app each time a
    requester is offered a price, so it can let them answer (`POST {prefix}/mine/{id}/accept|decline`).
    After every requester declines, a different amount, `/quote free` or the accepted label reopens
    the item.
  - `requests.Mount` (JSON routes, rate limited, one 404 for unknown and forbidden items) and
    `requests.Page`, a templ page with plain JavaScript and CSS.
  - `requests.NewSQLStore` (SQLite, MySQL, PostgreSQL), `NewMemoryStore`, `NewFakeTracker`, and
    `requeststest` for the shared store contract and an end-to-end scenario.
  - `Config.StartFrom`: where the first catch-up starts. Left zero, an app that already has intakes
    queues nothing recorded before the queue's first start.
  - Events: `ItemArrivedEvent`, `ItemChangedEvent`, `PriceOfferedEvent` and `ErrorEvent`, published
    after the commit.
- **`pkg/support`**, for the request queue (non-breaking):
  - `Service.SetBoundaries(fn)` and the `refuse_request` tool, only when the hook returns rules.
  - `Service.PostNotice(ctx, ticketID, text, key)`: an idempotent system message from outside a turn.
    Never call it from a chat event listener for the same ticket: the ticket lock is not re-entrant.
  - `support.IntakeRefusedEvent`, `IntakeStatusRefused`, `Intake.Reason`, `Intake.RecordingID` and
    `IntakeFilter.Since`.
- Docs: [Request Queue](docs/requests.md); [AI Support Chat](docs/support-chat.md) covers the new hook,
  tool, event, `PostNotice` and intake fields.

### Changed

- **Upgrading `pkg/support`: run `SQLStore.Migrate` again.** The intakes table gains the columns `reason`
  and `recording_id`. The request queue's tables are new (`requests.SQLStore.Migrate`).

### Notes

- Finished queue jobs are kept in the jobs table; nothing prunes them yet.
- MySQL and PostgreSQL were exercised by CI only, not run locally. The live GitHub test (`TestLive`)
  has not been run against real GitHub. The Sinhala, Tamil, Arabic, Spanish and German texts were not
  reviewed by native speakers. The requests page was checked in Chrome only.

---

## [v1.39.0] - 2026-12-13

### Added

- **`pkg/ai`**: a provider-neutral interface for chat models (`ai.Provider`), with a registry
  (`Register`, `Use`, `Get`, `Default`), tool calling, and `ai.NewFake` for tests.
  - `pkg/ai/anthropic`: a Claude driver over `pkg/http`. It keeps the model's thinking blocks as
    opaque parts, so callers must append `Response.Assistant` unchanged after a tool call. Its unit
    tests use a fake HTTP client; `TestLive` (opt-in) runs it against the live API.
  - Token budgets: `ai.NewMemoryBudget` and `ai.NewSQLBudget`, per key and UTC day, 200,000 tokens by
    default, 0 for unlimited.
  - `ai.Response.StopReason`: why the model stopped (`end_turn`, `tool_use`, `max_tokens`, `refusal`,
    ...), filled by the Anthropic driver. The driver's default `MaxTokens` is 4096
    (`anthropic.DefaultMaxTokens`).
- **The AI turn in `pkg/support`**: replies come from the registered provider, which can search the
  knowledge base, record a bug report or feature request (`support.Intake`), and hand the chat to
  staff. A failed call or a used-up budget shows a localized system notice, never invented AI text.
  A refusal stores no AI text; a reply cut at the token limit never runs its tool calls, and its text
  is marked "(reply cut short)". When a turn fails after a hand-off or a recorded report, the notice
  says so.
- **`support.ErrorEvent`** (`TicketID`, `Op`, `Err`): provider, budget, speech, tool store and HTTP
  `server_error` failures are dispatched to `OnEvent` listeners so operators can log them. It never
  carries a key and is never sent to browsers.
- **`support.NewSQLStore`**: tickets, messages, recordings and intakes in SQL, built with
  `database.Dialect`. It runs in the integration tests on SQLite, MySQL and PostgreSQL.
- **`support.Mount`**: HTTP routes for the chat (tickets, messages, voice, hand-off, recordings,
  staff replies and resolve), live updates over server-sent events, rate limits and size limits.
  - Message JSON carries `recording_id` next to `audio_url`.
  - `POST /tickets/{id}/messages` and `/voice` responses carry `ticket: {mode, status}`, and a
    reopened ticket is broadcast as a `ticket` event.
  - Staff reply and resolve answer `409 not_live` unless the ticket is in live mode.
  - Recordings answer `Range` requests; `POST /tickets/{id}/human` shares the message rate limit;
    rate limits count per tenant and user key.
- **`support.Widget`**: a chat widget (templ and plain JavaScript) with a voice button. It sends the
  CSRF token that `middleware.CSRF` checks (meta tag, else the `XSRF-TOKEN` cookie, in
  `X-XSRF-TOKEN`).
- **`Service.SendVoiceMessage`** and **`support.NewHTTPSpeechProcessor`**: voice messages through any
  OpenAI-compatible transcription endpoint.
- Docs: [AI Providers](docs/ai.md) and [AI Support Chat](docs/support-chat.md).

### Changed

- **`pkg/support`, for upgraders (GoFilament included).** Exported names and signatures are unchanged,
  but behavior is not:
  - Keyword replies and sample transcriptions are gone.
  - With no AI provider registered, every message is handed to staff.
  - With no speech driver, `SubmitVoiceFeatureRequest` fails with an error that wraps
    `ErrVoiceNotConfigured` (`speech processing failed: ...`); test it with `errors.Is`.
  - `EscalateToLive` now sets `TargetPanel`, and is idempotent: a ticket already in live mode (not
    resolved or closed) is left unchanged and no `TicketEscalatedEvent` is sent.
  - `GenerateMessageID` returns 128-bit IDs (`MSG-` and 32 hex digits) instead of 32-bit ones.
  - The in-memory store's `ListTickets` now matches `TenantID` and `PanelID` by exact equality; an
    empty filter field still means no filter.
  - Projects whose tests expect the old keyword replies and sample transcriptions (GoFilament has
    three) need a fake provider and a speech processor in those tests.
  - Staff reach a ticket only once it was handed to a person; a chat held only with the AI is private
    to its user.

---

## [v1.38.0] - 2026-12-11

### Added

- **`artisan migrate:hash`** and **`database.HashMigrations(dir)`** rewrite `atlas.sum` without the atlas
  binary, so projects that write their SQL migrations by hand don't need atlas at all.
  `make:migration` now updates `atlas.sum` this way when atlas isn't installed; before, it left the
  sum stale and `artisan migrate` refused the directory.

---

## [v1.37.1] - 2026-12-11

### Fixed

- **Website**: the docs for the newest release were missing (`/docs/latest/` returned 404) when its
  tag was made just after local midnight. Page dates come from the tag in the committer's time zone,
  so they could be ahead of the build machine's UTC clock, and Hugo skipped them as future pages.
  The site now builds them (`buildFuture = true`).

---

## [v1.37.0] - 2026-12-11

### Added

- **`pkg/auth/verify`**: one broker for verification codes and signed links, used by every sign-in flow.
  - Purposes: `VerifyContact`, `SignIn`, `ResetPassword` and `ChangeContact`.
  - Channels: email, SMS, WhatsApp and app push. The senders wrap `mail.Driver` and the notification
    SMS, WhatsApp and push drivers.
  - Codes are stored as HMACs and have a TTL, an attempt limit, a resend wait and an hourly send cap.
  - Links are single use. `PeekLink` reads one without using it up, so a GET doesn't sign anyone in.
  - Phone numbers are normalized to E.164, and addresses are masked for display.
  - Stores: `MemoryStore`, and `CacheStore` over any golaravel cache.
- **`oauth.AppleProvider`**: Sign in with Apple. It covers the web flow (form_post callback with a
  `SameSite=None` state cookie and an ES256 client secret), ID tokens from native iOS, and
  `ExchangeNativeCode`.
- **`oauth.IDTokenVerifier`**, with `GoogleIDTokens` and `AppleIDTokens`. It checks OpenID Connect ID
  tokens against the provider's JWKS (cached, and fetched again on rotation), plus expiry, issuer,
  audience and nonce. `GoogleProvider.UserFromIDToken` uses it for native Google Sign-In.
- **`oauth.User.EmailVerified`**, set by the Google, GitHub (emails API), Discord, generic and Apple
  providers.
- **`auth.JWTManager.VerifySigned`**: checks only the signature, for tokens from other issuers.
- **`notification.FCMDriver`** (`NewFCMDriver(serviceAccountJSON)`): pushes through FCM's HTTP v1 API.
  - It reaches Android, iOS (through APNs) and web apps from one Firebase project.
  - It signs in with a service account and caches the access token.
  - It sends to each token concurrently, with Android, APNs and Web Push options. Data values are turned
    into strings.
  - It retries once on 401, 429 or 5xx.
  - It reports dead tokens to `OnInvalidToken`, or removes them with `RemoveInvalidFrom(store)`, instead
    of failing the send.
- **`notification.Device` and `DeviceStore`**, with `NewMemoryDeviceStore`: the apps an account is
  signed in on, for pushes.

### Fixed

- `cache.MemoryStore.Increment` dropped the key's expiry, so counters made with `Add(key, 0, window)`
  never ran out. It now keeps the expiry, as Redis `INCRBY` does.

### Deprecated

- `notification.FCMPushDriver` uses FCM's legacy API, which Google shut down in 2024. Use
  `NewFCMDriver` instead.

---

## [v1.36.0] - 2026-12-10

### Added
- **Listing and cleanup** (`pkg/storage`): `storage.Lister` (local, memory, S3 `ListObjectsV2`), `storage.List`, `storage.Usage` (bytes per folder), `storage.PruneImages` (removes images nothing uses, with their sizes; recent files and `tmp-uploads/` are left alone) and `storage.HasDisk`.
- **Storage commands** (`pkg/storage/storagecmd`): `storage:usage`, `images:rebuild` and `images:prune` for an app's `ImageSource`. Prune refuses to run when the source reports no images, unless forced.

---

## [v1.35.0] - 2026-12-10

### Added
- **Images with sizes** (`pkg/imaging`, `pkg/storage`): `storage.PutImage` stores an upload as sent plus WebP sizes beside it (`<name>@thumb.webp`; `imaging.DefaultSizes` 160/480/960/1600 px wide, `imaging.IconSizes` 64/192/512 px squares), with `ImageSizePath`, `ImageSizes`, `ImageSizeURL`, `SrcSet`, `DeleteImage` and `RebuildImageSizes` (after the sizes change); `UploadedFile.PutImage`. `pkg/imaging` decodes JPEG, PNG, GIF and WebP from their bytes with byte and pixel limits checked before decoding, applies EXIF orientation, resizes (`Fit`, `Cover`, never enlarging) and encodes WebP (pure Go, `github.com/gen2brain/webp`), JPEG or PNG. See [docs/cloud-storage-and-s3.md](docs/cloud-storage-and-s3.md).
- The local file handler serves files with random names (`HashName`, `PutImage`) as `immutable` for a year.

---

## [v1.34.0] - 2026-12-08

### Added
- **Refusal reasons** (`pkg/mcp`): `Options.Refusal` says why `Authorize` refused a tool (e.g. "AI change is off for themes on your role"), returned to the AI app instead of the generic "you do not have permission".

---

## [v1.33.0] - 2026-12-07

### Added
- **Areas per AI connection** (`pkg/mcp/oauth`): `Options.Areas` offers the areas a user's AI could use on the consent page (checkboxes, all ticked, with an optional notice); the unticked ones are stored on the connection (`AuthCode.AreasOff`, `Token.AreasOff`, nil = all, so later areas are included), kept across refreshes, and exposed to tools as `oauth.AreasOff(caller)`. `Server.SetAreasOff` changes them (owner only); `StaticToken.AreasOff`. `SQLStore` stores them in a new `areas_off` column, which `Migrate` adds to existing tables.
- **`mcp.Tool.Group`**: the area a tool belongs to, for permission screens and per-connection areas (not sent to clients).

### Changed
- `oauth.Store` has a new method `SetAreasOff`; custom stores must add it (`oauthtest.Run` checks it).

---

## [v1.32.0] - 2026-12-07

### Added
- **AI connector alias paths** (`oauth.Options.AliasPaths`): serve one connector at a short URL as well, e.g. `/mcp` for a host's main panel. Each alias has its own protected resource metadata (`resource` is the alias URL), `MountConnector` mounts the MCP server there, the authorization server metadata is also served at the host root, and a token issued for any of the connector's URLs works at all of them. `Server.Audiences` and `Server.AliasPaths` list them.

---

## [v1.31.0] - 2026-12-07

### Added
- **`Context.Copy()`** returns a Context that stays valid after the handler returns and the Context is pooled again: it keeps the request, the container, the route parameters and a copy of the store (values set by middleware, such as the user or tenant) and writes its response nowhere. For goroutines that outlive the request, such as an AI tool call that timed out.

---

## [v1.30.0] - 2026-12-07

### Added
- **AI connector sign-in: OAuth 2.1 server (`pkg/mcp/oauth`)** ([docs](./docs/mcp.md#sign-in-oauth)):
  - Protected resource metadata (RFC 9728) and authorization server metadata (RFC 8414) per connector; `Mount` and `MountConnector` serve them with the connector.
  - Dynamic client registration (RFC 7591) for public clients, rate limited per IP; redirect URIs must be https or http on localhost and match exactly.
  - Authorization code flow with PKCE S256 only; `SignIn`, `Consent`, `Brand` and `Enabled` hooks; a branded consent page with a CSRF token that cannot be framed or cached; `PasswordSignIn` (email, password and TOTP, throttled).
  - Tokens bound to the connector URL, stored as SHA-256 hashes: access 1 hour, refresh 60 days sliding with rotation and reuse detection (a replaced refresh token revokes the connection), revocation (RFC 7009), static tokens for AI apps without OAuth.
  - `Server.Authenticate` for `mcp.Options`; `Store` with `MemoryStore` and `SQLStore` (`mcp_clients`, `mcp_auth_codes`, `mcp_tokens`; SQLite, MySQL, Postgres; `Migrate`); `Prune`; `oauthtest.Run` for custom stores.

---

## [v1.29.0] - 2026-12-07

### Added
- **AI connector: MCP server (`pkg/mcp`)** for AI apps (Claude, ChatGPT, Gemini, Cursor) ([docs](./docs/mcp.md)):
  - Streamable HTTP and JSON-RPC 2.0, protocol 2024-11-05 to 2025-11-25: whole-body reads with a cap, gzip and deflate bodies, batches, the request id on every error, `MCP-Protocol-Version` checks, one log line per request.
  - Sessions (`Mcp-Session-Id`) bound to the caller who opened them, in memory or Redis (`NewRedisSessions`, shared by several instances); SSE responses when the server must ask the client during a call; `notifications/cancelled`.
  - `Server` hooks `Authenticate`, `Authorize`, `Enabled`, `Info`, `Audit`, `ToolTimeout`; `Tool`, `Resource`, `Provider` and `Set`; `Args` getters that accept what models send; `Text`, `JSON` (with `structuredContent`) and `Error` results. Read-only tools need the `read` scope and others `write`; `tools/list` is filtered per caller and `tools/call` checks again. Go errors, timeouts and panics become `isError` results.
  - Confirmation levels `ConfirmNone`, `ConfirmByClient`, `ConfirmInChat` (form elicitation) and `ConfirmInPanel` (URL elicitation, or an approval link and a retry), set by `ConfirmPolicy` and per tool. Approvals (`ApprovalStore`, `MemoryApprovals`, `Server.Approve` / `Reject`) match one caller, tool and exact arguments, and run once. `Elicit` lets a handler ask its own question.
  - `Mount` on a GoLaravel router or group.
- **`context.ResponseWriter` has `Flush` and `Unwrap`**, so streamed responses (SSE) and `http.NewResponseController` work through GoLaravel handlers.

---

## [v1.28.0] - 2026-12-02

### Added
- **Ledger balances by account prefix:** `Ledger.BalancesByPrefix(ctx, AccountQuery, asOf...)` lists the scope's accounts that match a code prefix and type with their balances, paged, in one query for the accounts and one for all their balances (`ledger.BulkSummer`, implemented by the memory and SQL stores; other stores fall back to one call per account). `ledgertest.Run` checks it.
- **`Ledger.Tenancy()`** reports whether the ledger is kept per tenant, so a module can refuse a ledger that is not.
- **`pkg/tenantscope`:** the tenant scope rule shared by `pkg/ledger` and `pkg/invoice` is now public (it was `internal/tenantscope`), for modules that follow it.
- **WhatsApp notifications:** a `whatsapp` channel (`ChannelWhatsApp`, `WhatsAppNotification`, `WhatsAppMessage` with template support, `WhatsAppDriver`, `NewWhatsAppChannel`). It logs until the app registers a provider.

---

## [v1.27.0] - 2026-12-01

### Added
- **QR codes (`pkg/qrcode`)** for share links, app pairing and TOTP enrolment ([docs](./docs/qr-codes.md)):
  - `SVG`: one run-length path that scales cleanly and is safe to inline;
  - `PNG`, `DataURI` and `PNGDataURI`;
  - `Matrix`, for clients that draw the code themselves;
  - options `Size`, `WithLevel` (Low, Medium, Quartile, High), `Colors` (validated CSS hex) and `NoBorder`.

---

## [v1.26.1] - 2026-11-30

### Changed
- **The native migration runner now runs on Atlas's own `migrate.Executor`** (`ariga.io/atlas/sql/migrate`), not GoLaravel's port of it. Atlas's tested code now does all of this:
  - decides what is pending: baseline, out-of-order files and missing files;
  - executes each file statement by statement and writes its revision;
  - writes the baseline revision;
  - checks that the database is clean before a first run;
  - splits statements (with its PostgreSQL and SQLite drivers' lexers);
  - takes the advisory lock (with its PostgreSQL driver);
  - verifies `atlas.sum` (`migrate.Validate`).

  GoLaravel keeps only what lives in the atlas CLI, not in the library: the revision table store (Atlas's layout), one transaction per file, and loading from an `fs.FS`. The public API and the CLI are unchanged.
- **A partially applied `-- atlas:txmode none` file is now resumed** from the statement after the last one applied, as the atlas CLI does, instead of refusing to run. `ErrPartialRevision` now means it can't be resumed: its file is gone, or statements that already ran were changed.

## [v1.26.0] - 2026-11-30

### Added
- **Native migration runner** (`pkg/database`). Applying migrations no longer needs the `atlas` binary. See *Applying Migrations* in `docs/migrations-and-seeding.md`.
  - `database.Migrate`, `database.MigrationStatus`, `database.Baseline` and `database.LoadMigrations` take any `*sql.DB` and an `fs.FS`, so an app can `//go:embed` its migrations. `MigrateOptions` is optional.
  - **Integrity:** the directory is verified against `atlas.sum` the way Atlas does it. An edited, unhashed or removed file is named and nothing runs (`ErrChecksum`).
  - **Atlas's revision table:** history is kept in `atlas_schema_revisions` with Atlas's columns, statement counts and hashes. Databases migrated by `atlas migrate apply` and by the runner agree in both directions.
  - **Safety:**
    - each file and its revision row run in one transaction (`-- atlas:txmode none` opts a file out);
    - on PostgreSQL the run holds Atlas's own advisory lock, so concurrent app instances and the atlas CLI never migrate together;
    - the run stops at the first failing statement with a `*MigrationError` naming the file and statement;
    - recorded versions never re-run, and out-of-order files are refused (`ErrOutOfOrder`);
    - a first run on a database that has tables but no history is refused (`ErrDirtyDatabase`).
  - **Baseline:** marks every version up to a given one as applied without running it, as one Atlas-style baseline revision. It refuses an unknown version or a database that already has history.
  - Supports PostgreSQL and SQLite. MySQL is not supported natively.
- `artisan migrate:baseline <version>`.

### Changed
- `artisan migrate` and `artisan migrate:status` use the native runner for `postgres://` and `sqlite://` URLs. They fall back to the atlas CLI only when the binary has no driver for the URL, such as `mysql://`. The standalone `artisan` binary now registers the pgx and go-sqlite3 drivers. New flags: `--allow-dirty` and `--revisions-schema=`. `migrate --dry-run` lists the pending files.
- `migrate:diff`, `migrate:rollback`, `make:migration` and `Migrator` (`Apply`, `Status`, `Rollback`, `Hash`) still use the atlas CLI.

## [v1.25.2] - 2026-11-30

### Fixed
- **A recipient finishing payout onboarding from a link with no return URL landed on a 404** (a link copied from an admin screen). The return route now shows a short page saying whether the account can receive payouts.

## [v1.25.1] - 2026-11-30

### Fixed
- **A payout in an unapproved draft batch could be marked paid or failed**, which skipped the batch's approval. `MarkPayoutPaid`, `MarkPayoutFailed` and `MarkPayoutReturned` now refuse payouts that weren't sent yet (`ErrPayoutStatus`); approving the batch sends them first.

## [v1.25.0] - 2026-11-30

### Added
- **Payouts** (`pkg/payment`). Payouts move money out through the gateways you already configure, with the same keys, modes, tenancy and webhook URL. See `docs/payouts.md`.
  - **Payout accounts:**
    - a recipient's account at one gateway, with statuses `pending_onboarding`, `pending_verification`, `active`, `restricted` and `disabled`, plus the requirements still due;
    - a hosted onboarding link, and return and refresh routes (`/payments/payout-accounts/{id}/return|refresh`);
    - encrypted, masked bank details.
  - **Payouts:**
    - `SendPayout` is idempotent on `Key`, also under concurrent sends;
    - drivers get a per-attempt idempotency key, so a resend after a network error pays once;
    - a status machine: pending → processing → paid → returned, or failed or canceled;
    - `RetryPayout`, `CancelPayout`, `SyncPayout` and `SyncPayouts` (scheduled);
    - `MarkPayoutPaid`, `MarkPayoutFailed` and `MarkPayoutReturned` for manual transfers;
    - per-driver minimums, an optional daily limit per account (`Options.PayoutDailyLimit`), and the approver recorded on each payout.
  - **Batches:** draft → review (`PayoutBatchSummary`) → `SendPayoutBatch` (one call where the driver supports it) or `CancelPayoutBatch`.
  - **Events:** `payout.*` and `payout_account.updated`, plus a history (`PayoutEvents`) with webhooks deduplicated by event id.
  - **Drivers:**
    - `stripe`: Connect Express accounts, onboarding links, transfers with `Idempotency-Key`, `account.updated` and `transfer.*` webhooks, and an optional Connect webhook secret;
    - `paypal`: the Payouts API, single payouts and batches, `PAYMENT.PAYOUTS-ITEM.*` webhooks, and cancelling unclaimed items;
    - `manual_payout`, new: staff transfer the money and mark it paid. It takes no payments and isn't offered at checkout;
    - `test`: pretend accounts, onboarding and payouts (.13 fails, .66 returns).
  - **Driver interfaces:** `Payouter`, `PayoutAccountFetcher`, `PayoutOnboarder`, `PayoutStatusFetcher`, `PayoutCanceler` and `BatchPayouter`. `Driver.PayoutFields` and `PayoutMinimums`, and the features `Payouts`, `PayoutOnboarding`, `ManualPayouts`, `PayoutsOnly` and `NoWebhooks`.
  - **Storage:** `PayoutStore`, implemented by `MemoryStore` and `SQLStore`. `Migrate` adds four tables.
  - **Conformance suite:** `paymenttest.RunPayouts`, which the test, Stripe and PayPal drivers pass.
- **Go-live checklist:**
  - new item *A sandbox payout was paid*, required for payout-only gateways;
  - drivers without webhooks don't need one;
  - `ClearTestData` also clears test-mode payouts (`TestDataCleared.Payouts`).

## [v1.24.0] - 2026-11-30

### Added
- **Plans for features** (`pkg/features`). With `features.Options{Plans: ...}` a value resolves as *tenant override ?? plan value ?? default*, so a plan sets features for every tenant on it and `Reset` puts a tenant back on its plan. See *Plans* in `docs/tenant-features-and-settings.md`.
  - Plans in code: `features.NewPlan`, `features.Val`, `features.NewPlans` (with `Check` for startup validation). Plans from a database: implement `features.Plans` or use `features.PlansFunc`, and validate edits with `Manager.CheckPlanValues`.
  - `Resolved` gains `Source` (`tenant`, `plan`, `default`), `Plan`, and `Inherited` / `InheritedFrom` (what `Reset` would give, and from where); `Feature.Source` and `Manager.Plan` are new. `features:list --tenant` shows where each value comes from.
  - The plan is looked up once per request memo, and a failed lookup fails closed.
- **Double-entry ledger** `pkg/ledger`. See `docs/ledger.md`.
  - Accounts by code (`EnsureAccount`), and transactions that must balance per currency.
  - Idempotency keys: a replayed posting returns the first one.
  - `NoNegative` accounts can't be overdrawn, even by concurrent postings.
  - Also: `Reverse`, balances as of a date, and statements with running balances.
  - Per-tenant books, an in-memory store and a SQL store (SQLite, MySQL, Postgres), and the `ledgertest` suite for stores.
- **Invoices and credit notes** `pkg/invoice`. See `docs/invoices.md`.
  - Issuers with their own gapless number sequences (prefixes, padding, yearly reset).
  - Lines with tax: inclusive, exclusive, any rate in basis points, and reverse charge.
  - Draft → open → paid / void / uncollectible.
  - Payments are recorded once per `Ref`. Credit notes have their own sequence.
  - Events for each change, and per-tenant issuers for resellers.
  - Rendering: the templ HTML layout, custom renderers, and PDF through headless Chrome (`ChromePDF`) or any `PDFRenderer`.
  - Stores: in-memory and SQL, and the `invoicetest` suite for stores.

## [v1.23.0] - 2026-11-30

### Added
- **Payments per tenant.** With `payment.Options{Tenancy: true}`, a tenant (a store in a Shopify-like app, a reseller) has its own gateways, keys, mode and payments, beside the platform's own. See *Payments per tenant* in `docs/payment-gateways.md`.
  - **Scope:** each call works in the scope its context names: `payment.ForPlatform`, `payment.ForTenant` or `privacy.WithTenantID`. `privacy.WithBypassTenancy` gives read-only access to every tenant. It fails closed with `privacy.ErrTenantMissing`.
  - **Isolation:** another tenant's records answer `ErrNotFound`.
  - **Webhooks and returns:** webhooks, return visits and the billing run take the tenant from the record.
  - **Gateway ids:** tenant gateways get generated ids.
  - **Domains:** `Options.BaseURLFor` gives each tenant its own return and webhook URLs.
  - **Upgrading:** `Migrate` adds `tenant_id` to existing tables, and their rows become the platform's.
- **Sandbox and live key sets.** `GatewayConfig.ModeSettings` keeps a test and a live key set per gateway, and switching `Mode` keeps both. `Driver.CheckKeys` (Stripe and Tabby, using `payment.PrefixKeys`) refuses a key saved in the other mode's set.
- **Go-live checklist.** `Manager.ReadyForLive` checks:
  - the live keys, complete and accepted by the provider;
  - a verified webhook;
  - a sandbox payment and refund (and a recurring charge, optional);
  - HTTPS.

  `OverrideCheck` records who skipped an item and why, and fires `EventCheckOverridden`.
- **Sandbox help.** `Driver.Sandbox` gives each built-in driver's sandbox keys page, testing guide, test cards and how to receive webhooks locally.
- **Test gateway scenarios** (`Metadata[payment.TestScenarioKey]`):
  - a 3-D Secure challenge;
  - delayed webhooks;
  - refused refunds;
  - a saved method that declines every charge.

  Also new: an *Insufficient funds* button, charges ending in `.51` failing with insufficient funds, and `TestWebhookEvent` for duplicate deliveries.
- **Driver conformance suite** `pkg/payment/paymenttest`:
  - `Run` checks a driver against a fake provider: checkout, a settling webhook, forged, duplicate and late webhooks, refunds and tenant isolation. Every built-in driver passes it.
  - `Sandbox` runs a driver against its real sandbox from `PAYMENT_SANDBOX_<DRIVER>_<FIELD>`.
  - A nightly *Payment sandboxes* workflow runs it for every driver whose secrets are set.
- **Test data.** `Manager.ClearTestData` deletes a scope's test-mode payments, saved methods and subscriptions. `MethodQuery.Mode` and `SubscriptionQuery.Mode` filter by mode. `Manager.InTestMode`, `Option.Test` and `Manager.Warnings` support test-mode badges and admin warnings.

### Changed
- **Switching a gateway to live mode now requires the go-live checklist** (`ErrNotReadyForLive`). Gateways already live are not affected. `Options.SkipGoLiveChecklist` turns this off.
- **Live mode is refused outside production** when `Options.Environment` or `$APP_ENV` is set to anything but `production`, both when saving a gateway and when using one. Allow it with `Options.AllowLive` or `PAYMENT_ALLOW_LIVE=true`. Apps that set neither are not affected.
- The test gateway's webhook signature now covers an optional event id. Bodies built with `TestWebhookBody` keep working.

---

## [v1.22.2] - 2026-11-29

### Fixed
- **An error returned by a handler or middleware answered 200 with an empty body.** `Engine.ServeHTTP` discarded the error from the handler chain, so a handler that did `return err` without writing a response (a failed SQL query, say) sent the client a 200 with no body, and nothing was logged.
  - **Fix:** the error is now logged (method, path, status). When nothing has been written yet, the client gets a 500 with `{"error":"Internal Server Error"}`, the same response `Recovery` gives for a panic. The error text is never sent.
  - A response that was already written is kept. An error returned after a 4xx/5xx was written (`AbortWithError`, an access check that answered 401) is logged at debug level only. A client that went away is logged at info level.

---

## [v1.22.1] - 2026-11-28

### Fixed
- **Router: a fixed route registered before a `:param` sibling under the same parameter was shadowed.** For example, `/a/:id/notes/uploads` was registered before `/a/:id/notes/:child`, and requests to `/a/1/notes/uploads` reached the `:child` route.
  - **Cause:** a parameter node whose path continues didn't index its child. Later routes under that parameter then added a second branch instead of joining the first, and the first branch became unreachable.
  - **Fix:** routes now match the same way whatever order they are registered in.

---

## [v1.22.0] - 2026-11-27

### Added
- **Laravel-style file uploads.**
  - `c.File("avatar")`, `c.Files("photos")`, `c.HasFile` and `c.AllFiles` return `*storage.UploadedFile` (`golaravel.UploadedFile`).
  - `UploadedFile` methods:
    - `Store`, `StoreAs`, `StorePublicly` and `StorePubliclyAs`;
    - `HashName`;
    - `ClientOriginalName`, `ClientOriginalExtension` and `ClientMimeType`;
    - `MimeType` and `Extension`, both detected from the file's bytes;
    - `Size`, `IsValid`, `Open` and `Bytes`.
  - `Storage.PutFile`, `Storage.PutFileAs` and `Storage.DeleteMany`.
  - Validation rules accept `*UploadedFile` values.
- **`app.ServeStorage()`** serves the local disks at their URLs (`storage.Handler()` without the engine):
  - public files to anyone;
  - private files through `TemporaryURL` links;
  - direct uploads through `PresignedPutURL` links.
  - Responses send `nosniff` and a sandboxing CSP. HTML, SVG and XML are always downloaded, and dotfiles and directories get 404.
- **Disk visibility**:
  - `storage.Visibility(disk)` and `Storage.DisplayURL(path, ttl, disk)`;
  - `LocalDriver.SetVisibility`, and `S3Config.Visibility` (`AWS_VISIBILITY`);
  - the `public` disk is public.
- **`middleware.MaxBodySize(n)`** gives one route its own body limit, larger or smaller than `app.MaxBodyBytes`.
- **Test fakes**:
  - `gltest.FakeStorage(t, disk)`, an in-memory disk with `AssertExists`, `AssertMissing`, `AssertCount` and `AssertDirectoryEmpty`;
  - `gltest.FakeImage(name, w, h)` and `gltest.FakeUpload(name, kb)`;
  - `.UploadedFile()` and the request builder's `WithUpload`;
  - `storage.MemoryDriver` and `storage.Swap`.

### Changed
- **Method spoofing no longer parses whole multipart bodies before routing.** It reads only the fields before the first file, at most 64 KB, then replays them. Large uploads are left for the route, so its body limit applies.
- **The engine's body cap is now `middleware.LimitedBody`.** It still fails with `*http.MaxBytesError`.
- **`WithFile` in tests now sends the content type it is given.** It used to always send `application/octet-stream`.

---

## [v1.21.0] - 2026-11-27

### Added
- **`artisan make:syncable <Name> [field:type ...]`**: scaffolds an offline-synced entity.
  - **Ent schema** with `SyncableMixin`, `TenantMixin` and `SoftDeleteMixin`.
  - **Resource** (`app/synced/<name>.go`): an `offline.Resource` that loads, snapshots and applies the entity through the generated Ent client.
  - **Field types:** `string`, `text`, `int`, `int64`, `float`, `bool`, `time` and `counter`. A `counter` takes deltas, so concurrent sales add up.
  - **Ent setup:** it adds `--feature sql/execquery` to `app/generate.go`.
- **Offline point of sale in the example app**: products, sales and sale lines generated with `make:syncable`.
  - **Shop rules** (`example/app/pos`): sales are immutable, and prices and quantities can't be negative.
  - **Sync endpoints** at `/api/pos/sync`, with the tenant taken from the login token's new `tenant_id` claim.
  - **Demo till** at `/pos`. It can simulate going offline, sells with grouped pushes, and encrypts payloads.
  - **Ent-managed tables:** the sync tables are part of the example's Ent schema.
  - **Test:** `example/pos_test.go` runs the flow over HTTP.
- **Docs: [Offline-First Sync](docs/offline-sync.md)**. Covers resources, the protocol, conflicts, encryption and key rotation, devices, compaction (and why `Retain` matters), the clients, and the example.

---

## [v1.20.1] - 2026-11-27

### Added
- **Integration tests for the offline sync engine (`pkg/offline`) on MySQL and Postgres**: the engine's SQL store had only been tested on SQLite. It now runs in the integration suite on SQLite (both drivers), MySQL 8.4 and Postgres 17. No engine changes were needed.
  - **Sync flow.** `Migrate` runs twice. A repeated push is answered as duplicates and not applied again. A group with a rejected member rolls back entirely. The tests also cover paged pull with tombstones, `Engine.Record`, snapshot paging, tenant isolation, device listing and revocation.
  - **Concurrency.** Six devices push onto one counter while another device pulls. The puller sees every row, so no late commit is skipped, and no increment is lost.
  - **Compaction.** The horizon, resyncs for idle devices, and `CompactCLI`.

---

## [v1.20.0] - 2026-11-27

### Added
- **Offline sync for Flutter (`clients/flutter`, `SyncClient`)**: a Dart port of `@golaravel/offline` with the same wire protocol, for Android, iOS, desktop and web.
  - **Same model as the TypeScript client.** A local SQLite store (drift, raw SQL, no code generation) with an append-only outbox, ULIDs, hybrid logical clocks, rebase on pull, groups that are never split across pushes, dead letters, snapshots and `410` resyncs, re-registration, and revocation.
  - **Optional encryption.** P-256 ECDH, HKDF-SHA256 and AES-256-GCM in pure Dart (pointycastle).
  - **Flutter-friendly API.** `status` is a `ValueListenable`, `table(...).watch()` is a stream for `StreamBuilder`, there is a `rejected` stream, and sync runs again when the app resumes.
  - **Device keys stay out of the database.** On Android, iOS and desktop they go to the platform keystore (`flutter_secure_storage`). On web, WebCrypto keeps them as non-extractable `CryptoKey`s in IndexedDB, like the TypeScript client. Keys an earlier build stored in the database are migrated and deleted. `keyVault:` accepts a custom store.
  - **Tested end to end.**
    - The fake-server suite was ported from TypeScript.
    - End-to-end tests run against the real Go engine in plaintext and encrypted mode.
    - A cross-client test has a TypeScript client and a Dart client sync one tenant through the Go server: shared creates and deletes, counter deltas that add up, field-level merges, and group rejection.
    - In Chrome, a web suite runs SQLite in WebAssembly on IndexedDB (data survives a reload) and checks the WebCrypto vault: keys are non-extractable and match the pure-Dart cipher.
- **Features endpoint (`pkg/features`)**: `mgr.Handler()` serves the tenant's `Public` features as `{"features": {...}}` for browsers, offline clients and mobile apps. Responses carry an `ETag`, and a matching `If-None-Match` gets `304` with no body, so polling is cheap. `Cache-Control: private, no-cache` keeps shared caches out. A request with no tenant gets `403`.
- **`FeatureClient` (`@golaravel/offline`)**: reads the endpoint and keeps the last known features in `localStorage` (or your own storage), so an offline device still knows which features are on. Reads are synchronous. A feature never seen is off. The client revalidates with the ETag, polls every 60 s, refreshes when the device comes online or the tab is shown, and emits `change` and `error`. End-to-end tests run it against the real Go handler.
- **Flutter client (`clients/flutter`, Dart package `golaravel`)**: GoLaravel's first Dart package, for Android, iOS, desktop and web. Its `FeatureClient` matches the TypeScript one. It caches with `shared_preferences`, revalidates with the ETag, polls, refreshes when the app returns to the foreground, and is a `ChangeNotifier` with `changes` and `errors` streams. Unit tests and an end-to-end test against the real Go handler run in CI.

---

## [v1.19.0] - 2026-11-27

### Added
- **Per-tenant features and settings (`pkg/features`)**: optional features and multi-choice settings with a default in code and an override per tenant.
  - **Typed definitions.** `features.Bool`, `Enum`, `Int`, `String` and `JSON[T]` declare a key, a default and metadata (label, group, `ManagedBy(SuperAdmin|TenantAdmin)`, `Public`). `Rules(features.Range(1, 50))` and `MaxLen` add checks.
  - **Defaults in code, overrides in `tenant_settings`.** A tenant has a row only when it differs from the default, and `Reset` deletes it. Adding a feature needs no migration or seeding.
  - **Validated writes, safe reads.** `Set` rejects values the definition does not allow. A stored value that later becomes invalid, such as a removed enum option, reads as the default and logs a warning.
  - **Fails closed.** Reads and writes without a tenant return `privacy.ErrTenantMissing`. With tenancy bypassed, reads return defaults and writes need `features.ForTenant(ctx, id)`.
  - **For settings pages and clients.** `Manager.All` lists every feature with the tenant's value in one query, `Public` returns only public ones, and the untyped `Manager.Set` parses form and CLI strings. The table is created by `Manager.Migrate` (SQLite, MySQL, Postgres) or by the Ent schema in `pkg/features/schema`.
  - **Cached reads.** With `Options.Cache` set, each tenant's values are one cache entry, shared across instances when the cache is SQL or Redis. Every write bumps a per-tenant version in the cache key, so a reader that loaded values just before a write can never serve them afterwards. If the cache fails, reads fall back to the database.
  - **Request memo.** `features.WithMemo(ctx)` loads a tenant's values at most once per request, however many features it checks.
  - **HTTP and Inertia.** `features.Require(f)` and `RequireValue(f, allowed)` let a request through only when the feature is on, or has an allowed value, for its tenant. Otherwise they respond `404` by default, or as set by `DeniedStatus`/`OnDenied`. They fail closed: `403` with no tenant, `500` on a lookup error. `features.Middleware()` installs the request memo, and `mgr.InertiaProp()` shares a tenant's public features with `inertia.Engine.ShareFunc`, a new way to share props computed per request.
  - **Artisan commands.** `features.NewCLI(mgr, out).Commands()` provides `features:list [--tenant=]`, `features:set`, `features:reset` and `features:prune [--dry-run]`, which deletes stored values of features no longer in code.
  - **Testing.** `features.Fake(ctx, values)` forces values for faked keys without a database or tenant. Unfaked keys still need a tenant. `features.NewInMemory` gives a manager with no database.
  - **`Changed` event.** `Set` and `Reset` dispatch `features.changed` with the tenant, key, old and new values, and the actor. A failing listener is logged and does not undo the write.
- **Offline sync engine, server core (`pkg/offline`)**: push/pull sync for offline-first clients such as POS terminals.
  - **Push is idempotent.** A retried mutation id comes back as a duplicate with its original outcome and is not applied again. Idempotency is per tenant.
  - **Each mutation is atomic.** It is applied in its own transaction together with its row in an append-only ledger. Mutations sharing a `group` are applied all-or-nothing.
  - **Transient failures keep order.** One stops the batch, and that mutation and everything after it come back as `retry`. Permanent ones come back as `rejected`, with the server's current record so the client can undo its local change.
  - **Pull cannot skip a change.** It returns each changed entity once, in its current state or as a tombstone, after a cursor. A per-tenant sequence lock makes ledger rows commit in order, so a change that commits late is never missed.
  - **Snapshots and resyncs.** `Snapshot` pages through an entity for first-time loading, and a cursor older than the retained history gets `410 resync_required`.
  - **Conflicts are settled with hybrid logical clocks.** Strategies: `FieldLWW` (default), `LWW`, `ServerWins`, `ClientWins`, or a custom `Resolver`. Counter fields take `inc` deltas that add up across devices. Device clocks too far ahead are replaced with server time.
  - **Admin edits reach devices.** `offline.ChangeHook` records writes made outside sync (admin panel, jobs) and stamps them with the server clock, so devices pull them and older offline edits don't overwrite them.
  - **HTTP endpoints and storage.** Devices are registered per tenant and can be revoked. The endpoints are `POST /devices`, `POST /push`, `GET /pull` and `GET /snapshot`. Tables are created by `Engine.Migrate` (SQLite, MySQL, Postgres) or by the Ent schemas in `pkg/offline/schema`, which also provides `SyncableMixin`. Ent apps enable the `sql/execquery` feature so resources write through their own `*ent.Tx`.
- **Offline sync: encryption, revocation, compaction (`pkg/offline`)**:
  - **Optional payload encryption.** With `Options.Keys` set, a device can register an ECDH P-256 public key. Both sides derive a per-device AES-256-GCM key (HKDF-SHA256, salted with the device id). From then on its push bodies and its push, pull and snapshot responses travel as `Envelope`s. The authenticated data binds each envelope to its direction, endpoint, tenant and device, and plaintext requests from an encrypting device are refused, so a leaked device id is not enough to push.
  - **Required encryption and key rotation.** `RequireEncryption` refuses devices without a key. Server keys rotate by listing old ones after the current one; devices whose key was retired get `403 reregister`.
  - **Device management.** New routes `GET /devices/current` and `DELETE /devices/current` (sign the device out), plus `Engine.Devices` for admin screens. Revoking a device deletes its key.
  - **Ledger compaction.** `Engine.Compact` deletes ledger history older than `Retain` that every active device has already pulled, raising the tenant's horizon first so concurrent pulls can't miss a deleted row. Devices idle longer than `ActiveWithin` no longer hold history back and resync when they return. Run it with `schedule.Call(eng.CompactTask(...)).Daily()` or as an Artisan command through `eng.CompactCLI`.
- **Offline sync client (`clients/offline`, npm `@golaravel/offline`)**: a TypeScript client for browsers and Tauri apps, with no runtime dependencies.
  - **Local first.** Reads and writes go to IndexedDB, so the UI never waits on the network.
  - **Append-only outbox.** Each change is an immutable mutation with a ULID and an HLC timestamp. Pushes are acknowledged per mutation, and a retried push is never applied twice.
  - **Rebase on pull.** Rows keep the server's confirmed state and replay pending local changes on top. A change the server rejects is undone and kept as a dead letter.
  - **Groups.** `batch()` sends changes that must apply together, and a group is never split across pushes.
  - **Encryption (optional).** WebCrypto ECDH/AES-GCM, compatible with the server, with non-extractable keys kept in IndexedDB.
  - **Sync loop.** Exponential backoff with full jitter, honoring `Retry-After`. Sync runs again when the device comes back online or the tab becomes visible, and only one tab per database runs it.
  - **Error handling.** Resyncs on `410`, registers again after an unknown device, and stops when the device is revoked.
  - **Tests.** Unit tests run on fake IndexedDB. End-to-end tests (`npm run test:e2e`) run against the real Go engine, with and without encryption, and both run in CI.

### Fixed
- **Security: `privacy.TenantSQLInterceptor` did not filter Ent queries**: it looked for a `WhereP` method, which generated `*XQuery` types don't have (only mutations do), so it skipped the tenant filter without an error and a query in one tenant's context returned other tenants' rows. It now adds `WHERE tenant_id = ?` through the query's generated `Where(...predicate.X)` method, and a query type it cannot filter fails with the new `privacy.ErrTenantScopeUnsupported` instead of running unfiltered. Apps using `TenantSQLInterceptor` should upgrade; `TenantScope` was not affected.
- **`privacy.TenantMutationHook` skipped tenant enforcement without an error**: an update or delete on a mutation without `WhereP` ran without the `tenant_id` filter, and a failed `SetField` on create was ignored, so the row could be saved without the tenant. Both now fail with `ErrTenantScopeUnsupported` before the mutation runs. Generated Ent mutations with `TenantMixin` were not affected.

## [v1.18.0] - 2026-11-24

### Added
- **Payment gateways (`pkg/payment`)**: one payment API with gateway drivers as plugins. The manager creates payments and sends customers to the gateway (redirect, auto-posted form or client secret). It confirms return visits and verifies webhooks through the driver, moves payments through a state machine that ignores stale and duplicate notifications, and handles refunds, captures, voids and status sync. Status changes fire `payment.*` events. Gateway settings follow each driver's schema, with secret fields encrypted at rest. `MemoryStore` and `SQLStore` (SQLite, MySQL, Postgres) are included.
- **Built-in gateway drivers**: Stripe (`pkg/payment/stripe`), PayPal (`paypal`), PayHere (`payhere`), OnePay (`onepay`), Tabby (`tabby`), Tamara (`tamara`) and a no-account test gateway. `gateways.Provider(mgr)` installs them and mounts the `/payments` routes.
- **Saved cards, charging and subscriptions**: `SavePaymentMethod` (preapproval) and `Charge` (merchant-initiated charges on a saved card). `Subscribe` runs subscriptions either through the gateway (PayHere Recurring, Stripe Billing, PayPal Billing) or billed by the manager on a saved card with `RunDueSubscriptions`, which retries declines. Also `CancelSubscription`, `RetrySubscription`, `SyncSubscription`, renewals recorded as payments, `subscription.*` and `payment_method.*` events, and SQL tables for both.
- **`middleware.CSRF(except...)`**: paths to skip, exact or with a trailing `*` for a prefix, for third-party POSTs such as gateway webhooks.

## [v1.17.2] - 2026-11-17

### Fixed
- **TOTP clock-drift tolerance was off by default**: `NewTOTPManager(TOTPOptions{...})` with `SkewWindow` left out (as `WorkflowController` and gofilament do) took the zero value as "no tolerance", so only the current 30-second code worked and a phone clock a few seconds off, or a code typed just as it changed, was refused. `SkewWindow: 0` now keeps the default of one step either side; use the new `auth.NoSkew` to accept only the current step.

## [v1.17.1] - 2026-11-17

### Fixed
- **`session.StartSession(mgr)` built the default manager**: it resolved `DefaultManager()` before looking at the manager passed in, so apps with their own manager still built the unused default and logged its "no SecretKey" warning. The default is now resolved on the first request, and only when no manager is given.
- **Session CSRF check timing (`session.VerifyCSRFToken`)**: the token was compared with `!=`; it now uses a constant-time comparison (like `middleware.CSRF`) and refuses an empty session token.

## [v1.17.0] - 2026-11-17

### Added
- **Session login (`pkg/auth`)**: `auth.Login`, `auth.Logout`, `auth.LogoutOtherDevices`, `auth.SessionGuard` / `SessionGuardFunc` and `auth.UserProviderFunc`, so server-rendered sites can log in with the session cookie instead of a JWT. Login regenerates the session id and deletes the old one, and renews the CSRF token. Logout destroys the session and issues a new CSRF token.
- **Sessions linked to users (`pkg/session`)**: the SQL driver has a nullable, indexed `user_id` column (`Migrate` adds it to existing tables). `Manager.DestroyUserSessions(userID, except...)` ends a user's sessions on the memory, file, SQL and Redis drivers. The cookie driver returns `ErrUserSessionsUnsupported`. New `Manager.Regenerate`, `Manager.Invalidate`, `session.ManagerFrom(c)` and the `UserSessionDriver` interface.
- **`auth.SQLResetTokenStore`**: password reset tokens in a `password_reset_tokens` table (SQLite, including `modernc.org/sqlite`, MySQL and Postgres), with `Migrate` and `PruneExpired`.

### Changed
- **No warnings at import**: the default session manager and disk manager are built on first use instead of at package load. The default session manager takes its key from `APP_KEY`. The "no SecretKey" warning is logged only when a manager is built without a key, and the storage "no signing secret" warning only when a URL is first signed with the random key.

## [v1.16.0] - 2026-11-16

### Security
- **Support ticket IDs (`pkg/support`)**: `GenerateTicketID` produced only 32 bits of randomness (`TKT-` plus 8 hex characters), which can be brute-forced. For visitors who aren't signed in, the ticket ID is their only access to the ticket, so IDs now carry 128 bits (`TKT-` plus 32 hex characters).

## [v1.15.0] - 2026-11-16

### Security
- **2FA bypass (`pkg/auth`)**: the `two_factor_token` returned after a correct password (before the second factor) was signed with the same secret as access tokens, so `BearerGuard` / `CookieGuard` accepted it as a full login. Two-factor authentication could be skipped entirely. Challenge tokens now use a derived key and their own audience, and the guards refuse them.
- **Auth workflows (`WorkflowController`)**:
  - **Throttling:** logins and 2FA codes are throttled through the `ratelimit` store (`LoginAttempts` / `LoginWindow`, `TwoFactorAttempts` / `TwoFactorWindow`). A 6-digit code can no longer be brute-forced.
  - **Account enumeration:** unknown emails take as long to reject as wrong passwords.
  - **Codes:** TOTP codes are single-use (`TOTPManager.VerifyCodeStep`). Recovery codes are refused when `UpdateRecoveryCodes` is not configured (they would never be used up), and no token is issued without a verified factor.
  - **Password resets:** only existing accounts get reset mail, the reply is the same either way, mails are throttled per address, and the reset link is URL-encoded.
  - **Disabling 2FA** requires the current password or a 2FA code.
  - **Errors:** callback errors are no longer sent to the client. Passwords over 72 bytes (the bcrypt limit) get a validation error instead of a 500.
- **OAuth**: the `state` and PKCE cookies are `Secure` on HTTPS.

### Fixed
- **Panics** in scheduled tasks (including `RunInBackground`), async event listeners and queue jobs crashed the process. They are now recovered: tasks report an error, and jobs are retried or sent to the dead-letter queue.
- **`schedule`**: `Exec` keeps only the last 64 KiB of command output. `OnOneServer` logs a warning when the default cache is the in-memory store, since it then only prevents duplicates within one process.

### Breaking
- **`POST /auth/two-factor/disable`** needs `password` or `code` in the body.
- **Recovery codes** are refused unless `WorkflowCallbacks.UpdateRecoveryCodes` is set.
- **Forgot-password** sends no mail when `FindByEmail` finds no user (the response is unchanged).
- **Existing 2FA challenge tokens** stop working (they expire within 5 minutes anyway).

## [v1.14.0] - 2026-11-16

### Security
- **Broadcast channels (`pkg/broadcast`)**:
  - **Anyone could listen on any channel.** The SSE handler took `?channel=`, and the WebSocket handler subscribed to whatever channel the client named. `broadcast.Channel("orders.{id}", fn)` now registers authorization callbacks, like Laravel's channel routes. `private-` and `presence-` channels without a rule are refused, and other channels stay public. `Options.Authorize` can decide every subscription instead.
  - **Cross-site WebSocket hijacking.** WebSockets accepted every `Origin`, so any site could open one with the user's cookies. Now only the same origin, clients that send no `Origin`, and `Options.AllowedOrigins` are accepted.
  - **Smaller fixes:** the SSE `connected` event escapes the channel name (it was written raw, allowing JSON and SSE frame injection), event names are stripped of newlines, channel names with control characters are refused, and a WebSocket may hold at most `MaxSubscriptions` (100) channels.
  - New: `SSEHandlerWith` / `WebSocketHandlerWith(Options)`.
- **Signed storage URLs (`pkg/storage`)**: `NewLocalDriver` signed temporary download and upload URLs with a hard-coded fallback key when `APP_KEY` / `STORAGE_SECRET` was unset, so anyone could forge them. It now uses a random per-process key (with a warning), and refuses the old public key.
- **Tenancy (`pkg/privacy`)**: `TenantMiddleware` trusted whatever tenant the client named (`X-Tenant-ID`, query, route parameter or subdomain). New `TenantMiddlewareOptions.Authorize` checks membership and answers 403 when it fails. Without it, a one-time warning is logged.
- **SMTP (`pkg/mail`)**: `Encryption: "starttls"` silently fell back to plain text when the server didn't offer STARTTLS (an attacker can strip the offer); it is now required. Connections and the SMTP conversation have timeouts (`SMTPConfig.Timeout`, default 30s).
- **HTTP client (`pkg/http`)**: response bodies are capped at 64 MiB (`MaxResponseSize`, `ErrResponseTooLarge`) instead of being read fully into memory.
- **Metrics (`pkg/telemetry`)**:
  - Path labels are capped (`MaxPaths`, default 500; the rest count as `other`), so random URLs can't grow the metrics without bound.
  - `NormalizePaths` now works: ID-like segments become `:id`.
  - `traceparent` IDs must be lowercase hex and non-zero.
- **Flutter (`pkg/flutter`)**: `Version` and `BuildID` are escaped in the injected HTML.

### Breaking
- **Cross-origin WebSockets:** browser WebSockets from another origin, such as a Flutter web build on a different host, need `broadcast.WebSocketHandlerWith(broadcast.Options{AllowedOrigins: [...]})`.
- **Private channels:** subscriptions to `private-` / `presence-` channels need a matching `broadcast.Channel` rule.
- **Signed storage URLs:** they stop working across restarts until `APP_KEY` or `STORAGE_SECRET` is set.
- **SMTP:** `Encryption: "starttls"` fails against servers that don't offer STARTTLS.

## [v1.13.0] - 2026-11-16

### Fixed
- **Form method spoofing didn't work.** `view.Method("PUT")` emitted a `_method` field, but nothing read it, so HTML forms could never reach PUT, PATCH or DELETE routes. The engine now routes a POST with `_method` (or an `X-HTTP-Method-Override` header) of PUT, PATCH or DELETE as that method, before routing. GET is never overridden. Turn it off with `Engine.MethodOverride(false)`.
- **`.env` parsing (`pkg/config`)**:
  - `export KEY=value` lines are read.
  - Unquoted values drop a trailing ` # comment`.
  - Double-quoted values support `\n`, `\"` and `\\`, and their closing quote skips escaped quotes. Single-quoted values are taken literally.
  - Read errors are reported instead of being ignored.

### Added
- Tests for `pkg/config` and `pkg/view`, which had none.

## [v1.12.0] - 2026-11-16

### Added
- **Request body read timeout**: `Engine.BodyReadTimeout` (default 2 minutes) and `middleware.BodyReadTimeout(d)` per route. Upgrade requests and requests without a body are not affected, and the deadline is cleared once the body has been read, so slow handlers and SSE streams keep working.
- **Cache stampede protection**: `Remember` runs the function once for concurrent misses (per process, and across instances on the SQL / Redis stores through a backend lock; `RememberLockTimeout`).
- **Atomic `Pull`** on the SQL and Redis stores (`Puller`; Redis `GETDEL`).
- **Validation**: `validation.Password()` (min / max / letters / mixed case / numbers / symbols / not-in list, one message per unmet requirement; `MultiRule`), `exclude`, `exclude_if`, `exclude_unless`, `exclude_with`, `exclude_without`, `required_array_keys`, and `dimensions` (PNG, JPEG, GIF).

### Changed
- **`artisan make:oauth`** now generates a working controller: a `FindOrCreate` hook, with a warning against linking accounts by email alone, issues the app's JWT instead of returning the provider profile and its access token. A test checks the generated code compiles.

### Fixed
- Routes with more than 127 handlers overflowed the `int8` chain index.

## [v1.11.0] - 2026-11-16

### Added
- **JWT with public/private keys (`pkg/auth`)**: `NewJWTManagerWithKey(privateKey, kid, ttl)` signs RS256 (RSA ≥ 2048), ES256 (P-256) or EdDSA (Ed25519) tokens, so other services verify them with only the public key.
  - **Verifying elsewhere:** `NewJWTVerifier(publicKey, kid)` and `NewJWTVerifierFromJWKS(json)` create verify-only managers, and `JWKS()` publishes the public keys.
  - **Rotation:** `AcceptKey(publicKey, kid)` keeps accepting old keys; tokens carry `kid` and are checked only against that key.
  - **Key files:** `ParsePrivateKeyPEM` and `ParsePublicKeyPEM` read PEM keys.
  - **Algorithm checks:** the algorithm always comes from the manager, never from the token. Key-based managers refuse HS256 (no confusion with a public key used as an HMAC secret), and secret managers refuse key-signed tokens.
  - **Interoperability:** the ES256 format is checked against the example in RFC 7515, appendix A.3.

### Fixed
- **`ratelimit.ThrottleMax` routes shared one counter.** The counter was keyed only by client IP, so traffic on a route with a loose limit used up a strict one elsewhere (for example a feed route locking users out of login). The limit is now part of the key.

### Deprecated
- **`middleware.RateLimiter`** now delegates to `ratelimit.ThrottleMax(n, time.Minute)` instead of keeping its own in-memory token buckets. It therefore uses the configured `ratelimit` store (shared between instances with the Redis store) and sends the standard `X-RateLimit-*` headers. Use `ratelimit.ThrottleMax` or `ratelimit.Throttle` directly.

## [v1.10.0] - 2026-11-16

### Added
- **CI (`.github/workflows/ci.yml`)**: every pull request and push to master runs `go vet` and `go test -race ./...`, plus an integration job against real MySQL 8.4, Postgres 17 and Redis 7.
- **Integration tests (`integration/`, a separate module)** run on whichever backends are configured (`GOLARAVEL_TEST_MYSQL_DSN`, `GOLARAVEL_TEST_POSTGRES_DSN`, `GOLARAVEL_TEST_REDIS_ADDR`); SQLite always runs. They cover:
  - the SQL and Redis session drivers;
  - the SQL and Redis cache stores, including concurrent increments, tags and locks shared between two instances;
  - validation `unique` / `exists`;
  - the Redis client;
  - the queue and rate limiter Redis code.

### Changed
- **One Redis client.** `pkg/queue` and `pkg/ratelimit` now use the shared `pkg/redis` client instead of their own copies. The queue's copy put a connection back into the pool after a network error, so later commands could read a half-finished reply. Blocking pops use the new `Client.DoTimeout`. `redis.Open` creates a client without contacting the server.
- `ratelimit.RedisStore.Clear` uses `SCAN` instead of `KEYS`, so it doesn't block a large Redis. New `RedisStore.Close`.

### Fixed
- **Redis rate limiter could be exceeded.** `Hit` counted and then added in separate commands, so concurrent requests (for example a burst of login attempts across instances) could all pass the limit. The trim, count and add now run in one Lua script; 50 concurrent hits with a limit of 10 admit exactly 10.
- **Delayed jobs on custom queues never ran.** The Redis queue only moved due jobs for `default`, `high` and `low`; now it moves them for every queue `Later` was called with. Only the worker whose `ZREM` removed a job pushes it, so two workers can't run the same delayed job twice.
- **Container singletons (`pkg/container`)**: double-checked locking read `instance` without synchronization (a data race the new `-race` CI run found), and a singleton whose value was nil was rebuilt on every resolve. An atomic ready flag fixes both.
- **SQL cache `Increment` on Postgres** (found by the new integration run): two concurrent first increments of a new key could both read 0, losing an update, because `SELECT ... FOR UPDATE` locks nothing when the row is missing. The row is now inserted before it is locked, and increments retry on deadlocks and serialization failures.
- **SQL cache locks on MySQL**: re-acquiring a lock without expiry by its own owner returned false, because MySQL counts an UPDATE that changes nothing as 0 affected rows. The owner is now checked directly.

## [v1.9.0] - 2026-11-16

### Added
- **Validation rule engine (`pkg/validation`)**: `validation.Make(data, validation.Rules{...})` with Laravel-style rule strings.
  - **Rules:** presence (`required*`, `sometimes`, `nullable`, `prohibited*`, `accepted`, ...), types and formats (`string`, `integer`, `numeric`, `decimal`, `boolean`, `array`, `json`, `email`, `url`, `uuid`, `ip`, `alpha*`, `regex`, dates, `timezone`), sizes that follow the field type, comparisons (`confirmed`, `same`, `gt`/`lt` against numbers or fields, `in`, `distinct`, `before`/`after`), files (`file`, `image` without SVG, `mimes` / `mimetypes` checked against the sniffed content, `extensions`) and database `unique` / `exists`.
  - **Fields:** nested and wildcard fields (`items.*.sku`), `bail`, custom `Rule` values / `RuleFunc`.
  - **Messages:** custom messages (`field.rule`), attribute names, and translation keys (`validation.<rule>`).
  - **Output:** `Validated()` returns only the fields listed in the rules.
  - **Database rules:** `SQLChecker(db, dialect)` and `SetDefaultDB` answer `unique` / `exists`, with table and column names checked.
  - **Form requests:** they can implement `Rules()`, `Messages()` and `Attributes()`, and `ValidateAndRespond` merges their errors with `Validate(v)`. `Validator.Check(field, value, rules)` uses rule strings inside `Validate`.
  - **Handlers:** `ValidateRequest(c, rules)`, `RequestData(c)` (JSON, urlencoded and multipart input) and `Validated(c)`.
  - **Scaffold:** the `lang/<locale>/validation.json` that artisan generates has per-type `min` / `max` messages.

### Changed
- `ValidateAndRespond` accepts an empty JSON body (rules decide what is required) and reads form input as well as JSON. The existing fluent methods are unchanged.

## [v1.8.0] - 2026-11-16

### Added
- **Persistent sessions (`pkg/session`)**:
  - `NewSQLDriver(db, dialect)` (SQLite, MySQL, Postgres; `Migrate` creates the table; idle sessions expire on read and are removed by `GC`) and `NewRedisDriver(client)` (TTL = session lifetime). Sessions survive restarts and are shared between instances.
  - Both drivers take the lifetime from the `Manager`.
  - `Manager.StartGC(ctx, interval)` runs the driver's GC. Nothing called it before, so memory and file sessions were never cleaned up.
- **Shared cache stores (`pkg/cache`)**:
  - `NewSQLStore(db, dialect)` (with `Migrate` and `Prune`) and `NewRedisStore(client)` implement the full `Store` API through a small `Backend` interface (`NewBackendStore`).
  - Values are stored as JSON. `Add`, `Increment` and locks are atomic in the backend.
  - Tag versions live in the backend, so a tag flush reaches every instance. Redis `Flush` only deletes keys under the store prefix.
- **Password reset tokens (`pkg/auth`)**:
  - `ResetTokenStore`, with `NewMemoryResetTokenStore` (the default) and `CacheResetTokenStore(cache.Store)`.
  - Configure the store with `NewPasswordResetBrokerWithStore` and `WorkflowConfig.ResetTokens`.
  - Only token hashes are stored, and emails are trimmed and lower-cased.
- **`pkg/redis`**: a small pooled RESP client (`New`, `Do`, `String`, `Int`, `Scan`) with per-command deadlines. Broken connections are dropped rather than reused. `pkg/redis/redistest` is an in-process fake for tests.
- **`database.Dialect`** (`SQLite`, `MySQL`, `Postgres`, `ParseDialect`): placeholder rebinding, upsert / insert-ignore statements and column types for SQL-backed stores.

### Notes
- The SQL stores are tested on SQLite only. The MySQL and Postgres statements follow each engine's syntax but have not been run against a server.
- `pkg/queue` and `pkg/ratelimit` still use their own copies of a Redis client. They can move to `pkg/redis` later.

## [v1.7.0] - 2026-11-16

### Security
- **Mail header injection (`pkg/mail`)**: the subject, From/To/Cc/Bcc/Reply-To, custom headers and attachment filenames were written into the message headers as-is. A line break in user input (for example a contact-form name or subject) could add headers such as `Bcc` and turn the app into a spam relay. `BuildMIME` now returns `ErrInvalidHeader` for line breaks, unparsable addresses and invalid header names.
- **Metrics and health report (`pkg/telemetry`)**: `MountOptions.Authorize` guards `/metrics`, `/health` and the report attached to a failing `/readyz`. `/livez` and the `/readyz` status stay public for probes.

### Added
- **Mail encoding**: non-ASCII display names and subjects are RFC 2047 encoded, attachment names are RFC 2231 encoded, and custom headers are written in sorted order.
- **`SecureHeaders(SecureHeadersOptions{...})`**: `ContentSecurityPolicy` (or `CSPReportOnly`), `PermissionsPolicy`, `FrameOptions` and `HSTSMaxAge`; `middleware.StrictCSP` is a starting policy. `SecureHeaders()` with no options behaves as before.
- **JWT**:
  - `JWTManager.Issuer` / `Audience` stamp `iss` / `aud` on issued tokens and require them on verified ones.
  - Tokens carry `nbf` and a random `jti`, and a future `nbf` is rejected.
  - `Leeway` tolerates clock skew, and `RotateFrom(oldSecrets...)` keeps accepting tokens signed with previous secrets.
  - Tokens without these claims still verify.

### Changed
- Attachment filenames without special characters are written unquoted (`filename=invoice.pdf`), as `mime.FormatMediaType` produces. This is valid MIME.

## [v1.6.0] - 2026-11-16

### Security
- **Sessions (`pkg/session`)**: `DefaultConfig` shipped a hard-coded `SecretKey`, so anyone could forge cookie-driver sessions (for example, signing in as any user). With no key, or with that old key, a random key is generated per process and a warning is logged. Set `Config.SecretKey` in production.
- **Sessions**: passing any `Config` turned `HttpOnly` and cookie encryption off, because unset bools are `false`. Both are now always on.
- **Session file driver**: the session id from the cookie was joined into a file path with only `filepath.Clean`, so `../` escaped the session directory. Ids must now be plain tokens.
- **CORS (`middleware.CORS`)**: any `Origin` was reflected whenever `AllowedOrigins` was not exactly `["*"]`, with credentials when `AllowCredentials` was set. Only listed origins (or ones `AllowOriginFunc` accepts) are reflected now. `"*"` never sends credentials, and `Vary: Origin` is always set.
- **Recovery**: the panic value (which can hold SQL, file paths or secrets) was sent to the client. It is now only logged.
- **Request bodies**: nothing capped them, so one large body could exhaust memory. `Engine` limits bodies to 32 MiB by default (`Engine.MaxBodyBytes(n)`; `n <= 0` removes the limit). `Run` caps request headers at 1 MiB.
- **Queue dashboard**: `MountDashboard` exposed job payloads and retry, delete and flush actions to anyone. The new `MountDashboardWith(r, DashboardOptions{Prefix, Authorize})` checks `Authorize` on every route, and the routes that change state refuse cross-site browser requests.
- **JWT (`pkg/auth`)**: an empty secret signed tokens with an empty HMAC key. `GenerateToken` / `VerifyToken` now return `ErrEmptySecret`. Tokens whose header is not `HS256` are rejected. The example app no longer falls back to a hard-coded JWT secret.
- **CSRF**: tokens are compared in constant time, and the cookie is `Secure` behind an HTTPS proxy.
- **`middleware.RateLimiter`**: buckets were keyed by the raw connection address, so every client behind a proxy shared one, and old buckets were never removed. It now uses `ClientIP()` and forgets idle clients.
- **`SecureHeaders`**: sends `X-XSS-Protection: 0` (current OWASP advice) and HSTS on HTTPS requests.

### Added
- `JWTManager.RevokedUsing(fn)` / `ErrTokenRevoked` to reject tokens after logout or a password change.
- `CORSOptions.AllowOriginFunc`; `session.Config.AllowScriptAccess` / `DisableEncryption`; `queue.DashboardOptions`; facade `Queue.MountDashboardWith`.

### Breaking
- `session.Config{HttpOnly: false}` / `Encrypt: false` no longer turn those off; use `AllowScriptAccess` / `DisableEncryption`.
- Apps that relied on the built-in session `SecretKey` get a random key per process, so sessions end on restart until a key is configured.
- `middleware.CORS` with a list of origins no longer allows unlisted origins.
- `queue.MountDashboard` (no `Authorize`) answers 403 on every route; switch to `MountDashboardWith`. If the routes already sit behind your own auth middleware, pass `Authorize: func(*context.Context) bool { return true }`.
- Request bodies over 32 MiB fail to read unless `Engine.MaxBodyBytes` is raised.
- `NewJWTManager("")` can no longer issue or verify tokens.

## [v1.5.0] - 2026-11-16

### Security
- **`Context.ClientIP()` (`pkg/context`)**: it trusted the first `X-Forwarded-For` value from any peer, so clients could spoof their IP (rate limits, logs). Forwarding headers are now only believed when the direct peer is a trusted proxy, and `X-Forwarded-For` is read from the right, skipping trusted hops. The default trusted networks are loopback and private ranges (a reverse proxy on the same host or private network). Configure others with `context.SetTrustedProxies(cidrs...)`; call it with no arguments to ignore forwarding headers. IPv6 `RemoteAddr` values are now returned without brackets.

### Breaking
- Apps behind a proxy or CDN that connects from **public** addresses (for example Cloudflare) now see the proxy's IP until its ranges are passed to `context.SetTrustedProxies`.

## [v1.4.1] - 2026-11-11

### Fixed
- **Router (`pkg/router`)**: a static route registered after a sibling parameter route (for example `/items/reorder` after `/items/:id/...`) was never matched; the parameter route answered instead. Static children now always take precedence regardless of registration order.
- **Database sessions (`pkg/database`)**: raw statements through Ent (`client.ExecContext` / `client.QueryContext`) bypassed the request session and therefore its transaction and row level security settings. `SessionDriver` now routes them into the session.

## [v1.4.0] - 2026-11-10

### Added
- **Request-Scoped Database Sessions (`pkg/database`)**:
  - `Session`: a transaction that starts lazily on the first statement and runs an optional `SessionInit` hook, e.g. to set a role or tenant variable for PostgreSQL row level security. Requests that never touch the database never open one.
  - `SessionDriver` / `NewSessionDriver`: an Ent SQL driver that routes statements into the `Session` carried by the statement's context; nested `client.Tx(ctx)` calls are backed by savepoints.
  - `SessionMiddleware`: gives each request a session, committing when the handler chain succeeds and rolling back on error or panic.
  - `WithSession`, `SessionFromContext` and `WithoutSession` context helpers.

## [v1.1.2] - 2026-11-01

### Fixed
- **Cross-Platform Telemetry (`pkg/telemetry`)**:
  - Replaced Unix-only `syscall.Statfs` in `DiskCheck` with OS-specific implementations (`disk_unix.go` and `disk_windows.go` via Win32 `GetDiskFreeSpaceExW`).
  - Enables clean cross-compilation for Windows (`GOOS=windows GOARCH=amd64`).

---

## [v1.1.1] - 2026-11-01

### Added
- **HTTP Interoperability**:
  - `WrapHandler(http.Handler)` converts standard `http.Handler` into GoLaravel `context.HandlerFunc`.
  - `WrapHandlerFunc(http.HandlerFunc)` converts standard `http.HandlerFunc` into GoLaravel `context.HandlerFunc`.

---

## [v1.1.0] - 2026-10-31

### Added
- **Full Localization & Translation Subsystem (`pkg/translation`)**:
  - Laravel-style JSON dictionaries for grouped files (`lang/{locale}/{group}.json`) and flat root files (`lang/{locale}.json`).
  - Parameter interpolation with automatic casing matching (`:name`, `:Name`, `:NAME`).
  - Pluralization / choice engine (`SelectPlural` / `TransChoice`) supporting singular/plural (`apple|apples`), exact numbers (`{0}`), and numeric ranges (`[1,5]`).
  - Embedded `fs.FS` (`//go:embed`) and filesystem directory (`LoadDir`) loaders.
  - Automated HTTP `translation.Middleware` with prioritized locale resolution: URL query (`?lang=`), route parameters (`:lang`), session keys, cookies, and weighted `Accept-Language` HTTP headers.
  - Request context helpers (`c.Trans()`, `c.TransChoice()`, `c.GetLocale()`, `c.SetLocale()`).
  - First-class Right-to-Left (RTL) language detection (`ar`, `fa`, `ur`, `he`, etc.), regional normalization (`ar-SA`, `fa-IR`), custom RTL registry (`RegisterRTL`), and direction helpers (`c.IsRTL()`, `c.Direction()`).
  - Artisan CLI generator command: `artisan make:lang <locale>`.
  - Top-level framework facade exports in `golaravel.go` (`Trans`, `TransChoice`, `SetLocale`, `GetLocale`, `IsRTL`, `Direction`, `Localization`).

---

## [v1.0.3] - 2026-10-31

### Fixed
- **Radix Router Catch-All Wildcard Integration (`pkg/router/tree.go`)**:
  - Fixed catch-all wildcard (`/*filepath`) registration when coexisting with existing static sub-branches under the same prefix (e.g., `/admin/assets/*`, `/admin/api/*`, and `/admin/*filepath`).
  - Added support for root/prefix exact match fallback to catch-all route handlers with empty string parameter (e.g. `/admin/` gracefully serving SPA index HTML).
  - Prevented invalid slice index and false conflict panics during radix child node insertion.

---

## [v1.0.2] - 2026-10-31

### Fixed
- **Zero-Allocation Radix Router Multi-Child Branching (`pkg/router/tree.go`)**:
  - Fixed route lookup on parameterized paths with multiple distinct static suffixes (e.g. `/:id/edit` and `/:id/delete`).
  - Search matching child prefix when transitioning past parameter delimiters instead of unconditionally falling back to first child.

---

## [v1.0.1] - 2026-10-31

### Fixed
- **Zero-Allocation Radix Router (`pkg/router`)**:
  - Prioritize static route matching over wildcard parameter children on shared path prefixes (e.g. `/users/create`, `/users/bulk`, `/users/export` alongside `/users/:id`).
  - Support seamless coexistence of static sibling routes and wildcard parameter nodes within radix tree nodes without route conflicts or panics.

---

## [v1.0.0] - 2026-10-30

### Initial Production Release 🎉

GoLaravel is an ultra-high-performance full-stack web framework that brings Laravel's unmatched developer ergonomics, expressive syntax, and robust architecture to the Go ecosystem — powered by compiled type-safety, zero-reflection execution, and multiplatform delivery.

---

### ⚡ Core Architecture & HTTP Foundation
- **Zero-Allocation Radix Router** (`pkg/router`):
  - Ultra-fast routing benchmarked at 150k+ req/sec with zero allocations per request.
  - Expressive route registration (`router.Get`, `router.Post`, `router.Group`, prefixes, nested groups).
  - Explicit and dynamic route parameters (`:id`, `{slug}`).
  - Built-in HEAD request fallback to matching GET routes.
  - Compile-time type-safe **Route Model Binding** (`router.BindModel[T]`, `router.BindPredicate[T]`) with automatic 404 aborts.
- **Context & Pool Management** (`pkg/context`):
  - Recycled HTTP contexts via `sync.Pool` eliminating GC pauses under extreme concurrency.
  - Rich helper methods: `.JSON()`, `.String()`, `.Status()`, `.Header()`, `.Cookie()`, `.Redirect()`, `.Query()`, `.Param()`, `.PostForm()`, `.File()`, `.SaveUploadedFile()`.
- **Top-Level Framework Ergonomics** (`golaravel.go`):
  - Unified facade exporting aliases and constructors (`golaravel.New()`, `golaravel.Default()`, `golaravel.Http`, `golaravel.Test()`, `golaravel.NewFaker()`).

---

### 🗄️ Database & Ent ORM Integration
- **Declarative Schema-as-Code** (`app/schema/`):
  - Schema definition using Facebook's Ent ORM code generation.
  - Seamless graph edge traversals, eager loading, and type-safe query builders.
- **Atlas Versioned Migrations & Seeding Engine** (`pkg/database`):
  - Zero-downtime, declarative migration diffing via Ariga Atlas (`atlas.hcl`).
  - Hierarchical database seeders with deterministic execution chains (`pkg/database/seeder.go`).
- **Ent Model Factories & Zero-Dependency Faker** (`pkg/database/factory`):
  - Generic model factories (`Factory[T]`) with immutable chaining, `.Count()`, `.State()`, `.Sequence()`, and hooks (`AfterMaking`, `AfterCreating`).
  - Ent database creators (`.Create`, `.CreateOne`) and in-memory stubs (`.Make`, `.MakeOne`).
  - Built-in Faker engine covering Person, Internet, Phone, Text, Business, Location, Numbers, and deterministic seed generation (`faker.Seed(12345)`).
- **Privacy Scopes & Soft Deletes** (`pkg/privacy`):
  - Ent soft delete mixin with automatic query filtering, `withTrashed()`, `onlyTrashed()`, and `forceDelete()`.
  - Multi-tenant privacy interceptors with tenant isolation across databases.

---

### 🛡️ Authentication, Authorization & Security
- **Multi-Guard Authentication Engine** (`pkg/auth`):
  - Session and JWT token-based authentication guards.
  - Argon2id password hashing with constant-time cryptographic verification (`pkg/hash`).
  - Scaffolding for TOTP Two-Factor Authentication (2FA) with RFC 6238 time-step windows and QR code generator.
- **Socialite / OAuth2 Multi-Provider Authentication** (`pkg/auth/oauth`):
  - Turnkey drivers for GitHub, Google, GitLab, Bitbucket, Discord, and Slack.
  - OpenID Connect (OIDC) support, PKCE verification, and cryptographically secure state cookies.
- **Fine-Grained Policy Authorization** (`pkg/auth`):
  - Resource gate policies (`Gate.Define`, `Gate.Allows`, `Gate.Denies`).
  - Policy scaffolding via `artisan make:policy`.

---

### 🍪 Sessions, Rate Limiting & Middleware
- **Encrypted Stateful Sessions & Flash Messages** (`pkg/session`):
  - Cookie and distributed Redis session stores.
  - AES-256-GCM encryption with HMAC tamper-proofing.
  - Flash message subsystem (`session.Flash()`, `session.GetFlash()`) with automatic next-request expiration.
  - Strict CSRF protection middleware with double-submit cookie validation and timing-attack-safe comparison.
- **Sliding-Window Rate Limiting & Tiered Throttling** (`pkg/ratelimit`):
  - High-precision sliding-window log algorithm over Redis and in-memory storage.
  - Named limiters with dynamic client keying (`ByIP`, `ByUser`, `ByHeader`, `BySubdomain`).
  - Standard RFC 6585 and draft IETF headers (`X-RateLimit-Limit`, `X-RateLimit-Remaining`, `Retry-After`).
  - Tiered burst multipliers and tiered quota policies.

---

### ⏱️ Queues, Background Workers & Task Scheduling
- **Redis Queue Driver & Priority Workers** (`pkg/queue`):
  - Robust worker pool supporting multiple named priority queues (`high`, `default`, `low`).
  - Exponential backoff retry policies with configurable retry counts.
  - Full-featured Dead-Letter Queue (DLQ) with CLI inspection, retry, and flush tooling.
  - Horizon-inspired real-time HTML Worker Dashboard with live throughput graphs, active workers, queue latencies, and DLQ management.
- **Advanced In-Process Cron Scheduler & Distributed Task Runner** (`pkg/schedule`):
  - Standard 5-field cron parsing (`* * * * *`, `@hourly`, `@daily`, `@weekly`).
  - Human-friendly fluent intervals (`EveryMinute()`, `EveryFiveMinutes()`, `HourlyAt(15)`, `DailyAt("02:30")`, `Weekdays()`).
  - Distributed mutual exclusion locks (`OneServer()`) preventing concurrent execution on clustered instances.
  - Overlap prevention (`WithoutOverlapping(timeout)`), background async dispatch (`RunInBackground()`), and lifecycle hooks (`Before()`, `After()`, `OnSuccess()`, `OnFailure()`).

---

### 📧 Mail, Notifications & Realtime Broadcasting
- **Advanced Mailables & Templ View Studio** (`pkg/mail`):
  - Fluent `Mailable` interface supporting HTML/plain-text bodies, attachments, embedded inline assets (CID), CC, BCC, and Reply-To.
  - SMTP transport driver and memory driver for testing.
  - Interactive **Mail Preview Studio** web interface with responsive viewport switching (Desktop, Tablet, Mobile) and source inspector.
- **Multi-Channel Notifications Engine** (`pkg/notification`):
  - Single notification dispatchable across multiple channels simultaneously: Mail, Database, Realtime Broadcast, Slack, and SMS (Twilio).
  - On-demand custom notification routing (`notification.Route()`).
- **Realtime WebSockets & SSE Broadcasting** (`pkg/broadcast`):
  - Public, private, and presence channels with client authorization guards.
  - WebSocket hub and Server-Sent Events (SSE) streaming engine.
  - Automatic broadcast event dispatching on Ent model lifecycle mutations.

---

### ☁️ Cloud Filesystem & Tagged Cache
- **Multi-Disk Cloud Filesystem** (`pkg/storage`):
  - Pluggable driver architecture supporting Local filesystem, Amazon S3, and MinIO.
  - AWS Signature Version 4 (SigV4) presigned PUT and GET URL generation for direct client uploads.
  - Direct file streaming, atomic writes, and metadata queries.
- **Tagged Cache Engine & Atomic Distributed Locks** (`pkg/cache`):
  - Tagged cache invalidation (`cache.Tags("users", "billing").Flush()`).
  - Atomic distributed locks with automatic expiration and ownership token verification.

---

### 🧪 Full-Stack HTTP Testing & Client Toolkit
- **HTTP Testing Harness & Assertion Toolkit** (`pkg/testing` / `golaravel.Test`):
  - Zero-overhead in-memory HTTP requests directly against framework handlers.
  - Fluent assertions: `.AssertStatus()`, `.AssertOk()`, `.AssertNotFound()`, `.AssertHeader()`, `.AssertJSON()`, `.AssertJSONExact()`, `.AssertJSONStructure()`, `.AssertViewIs()`, `.AssertViewHas()`.
- **Fluent HTTP Client & Mocking Engine** (`pkg/http` / `golaravel.Http`):
  - Fluent request builder (`WithToken()`, `WithHeaders()`, `WithTimeout()`, `Retry()`).
  - Deterministic HTTP mocking engine (`Http.Fake()`) with sequence responses and url-pattern matchers.

---

### 📊 Observability & Health Checks
- **Prometheus Metrics & OpenTelemetry Tracing** (`pkg/telemetry`):
  - Zero-allocation Prometheus metrics exporter (`/metrics`) tracking HTTP durations, throughput, active goroutines, and memory allocs.
  - W3C Trace Context propagation (`traceparent`, `tracestate`) and OpenTelemetry span collectors.
  - Subsystem Health Check Engine (`/health`) with disk space, memory, database, and Redis checks.

---

### 📱 Multiplatform Presentation Stacks
- **Templ SSR Components** (`pkg/view`):
  - Compile-time type-checked HTML templating with zero-reflection execution.
- **Inertia.js Protocol Adapter** (`pkg/inertia`):
  - First-class Inertia.js protocol adapter supporting React and Vue.js frontends without building an API layer.
- **Flutter Multiplatform Engine** (`pkg/flutter`):
  - Native embedding and serving of Flutter Web clients with client-side SPA routing fallbacks.
  - Showcase application: Real-World SaaS Invoicing application built with Flutter Web and Ent ORM.

---

### 🛠️ Artisan CLI Tooling
- **Project Wizard**: `artisan new <name>`
- **Full-Stack Scaffolder**: `artisan make:crud <Name> [--api | --web]`
- **Subsystem Generators**:
  - `artisan make:schema <Name>`
  - `artisan make:controller <Name>`
  - `artisan make:view <name>`
  - `artisan make:factory <Name>`
  - `artisan make:seeder <Name>`
  - `artisan make:migration <Name>`
  - `artisan make:job <Name>`
  - `artisan make:notification <Name>`
  - `artisan make:mail <Name> [--view]`
  - `artisan make:auth`
  - `artisan make:oauth <Provider>`
  - `artisan make:policy <Name>`
  - `artisan make:scope <Name>`
  - `artisan make:middleware <Name>`
  - `artisan make:limiter <Name>`
- **Runtime Commands**:
  - `artisan serve`
  - `artisan generate`
  - `artisan flutter:build`
  - `artisan migrate` / `migrate:diff` / `migrate:status` / `migrate:rollback`
  - `artisan db:seed`
  - `artisan queue:work` / `queue:failed` / `queue:retry` / `queue:flush`
  - `artisan schedule:list` / `schedule:run` / `schedule:work`
  - `artisan health`
  - `artisan version` / `--version` / `-v`
