# Wallet Card Store QA

Date: 2026-10-30

final result: passed

## Scope and Visual Reference

The user explicitly requested the reference's structure while preserving the
existing project's UI style. Acceptance is a quick amount grid above redemption,
with the existing typography, theme tokens, components and payment gateway.

- Source: `/var/folders/2x/2hq5qz056656x27q916sm6xw0000gn/T/codex-clipboard-b47d7a69-4d05-42fa-b972-1843993fbd37.png`
- Implementation: `http://localhost:3000/wallet`
- Admin: `http://localhost:3000/system-settings/billing/payment#card-store`
- Evidence directory: `/Users/liuyang/.codex-session-delete/codex-multi/relay-mu5jiwc0/codex-home/visualizations/2026/10/29/01a187d9-4aa3-7fb3-a3a3-0c345a69a90d/`

## Captures and Comparison

- Source image: 1515 x 587 pixels; source CSS viewport and density are unavailable.
- Browser captures: deviceScaleFactor 1, with 1440 x 1000, 390 x 844 and
  320 x 740 CSS viewports. The app uses an internal scrolling content area.
- Full comparison: `card-store-comparison.png`, 1440 x 1660 pixels. The source is
  scaled proportionally to 1440 x 558; the dark implementation remains 1:1 at
  1440 x 1000. Both images were opened together for comparison.
- Focused comparison: `card-store-focused-comparison.png`, 1440 x 720 pixels.
  The source purchase/redemption panel is cropped at (143, 180, 1281, 323) and
  scaled to width 720. The rendered Add Funds panel (1192 x 593) is scaled to
  width 708 beside it. This is a structure comparison, not a pixel fidelity claim.
- Additional evidence: `card-store-wallet-{desktop,mobile,compact}.png`,
  `card-store-wallet-{light,dark}-{desktop,mobile,compact}.png`,
  `card-store-redemption-{desktop,mobile,compact}.png` and
  `card-store-admin-{desktop,mobile,compact}.png`.
- State: Chinese interface, configured card store, four quick amount options,
  empty and populated redemption input, admin form with saved configuration.
- Browser API fixtures exercise configuration and redemption without making
  payments. Preview custom product URLs are test data. The real local database
  now has card store payment enabled with the supplied Catfk URL and four
  observed code face values: 5, 10, 50 and 100 USD. Their product URLs are blank,
  so all four inherit the main shop URL. Existing settings were preserved.
  No product deep links or promotional values were invented.
- Additional real-shop captures: `unified-card-store-wallet-{wide,desktop,mobile,compact}.png`
  and `cdk-catfk-shop-{wide,desktop,mobile,compact}.png`. Viewports include
  1920 x 1080, 1440 x 1000, 390 x 844 and 320 x 740.
- Gateway captures: `card-store-gateway-{light,dark}-{desktop,mobile,compact}.png`.
  The user's latest screenshot marks the existing gateway tabs as the requested
  location. Card Store Payment now follows Waffo, and the standalone sidebar
  entry has been removed.

## Findings

No actionable P0, P1 or P2 visual findings remain.

- Typography: existing application fonts and text sizes are retained. Amounts
  use the shared currency formatter and normalized interface locale. Labels
  remain readable in all seven supported languages.
- Layout: amounts precede redemption at every tested width. Desktop displays
  four amount columns; narrow viewports display two. The redemption input and
  submit action share a row when space permits and stack on narrow screens.
  No horizontal page overflow or clipped button labels was observed.
- Colors: existing semantic theme tokens are used in both light and dark mode.
  The screenshot's navy and gold palette is intentionally not copied.
- Assets: the flow uses existing Lucide icons and shared UI components. The
  reference contains no product imagery requiring replacement assets.
- Copy: the purchase-first, redeem-afterwards flow is explicit. Face values
  and purchase prices are distinguished in admin settings. No unsupported
  bonus, discount, exchange rate or automatic credit promise was added.
- Expected differences: existing Add Funds header, purchase instructions,
  business/invoice guidance, shop links and order-history entry are preserved.
  The screenshot's example values and promotional badges are not configuration.

Comparison history: the initial combined visual review found no actionable
P0/P1/P2 differences under the user's clarified style requirement. Final
production captures confirmed the same layout; no visual fix loop was needed.

## Interaction and Regression Checks

- Quick amounts open their configured URLs in new tabs, retain the entered code
  and do not create orders or call payment quote APIs. Blank product URLs inherit
  the main shop URL; explicit product URLs override it. Changing the main URL
  updates all default amounts without overwriting their stored empty URLs.
- Redemption keeps blank prevention, Enter submission, loading, retryable errors,
  success feedback and balance refresh.
- The embedded shop uses the effective card store URL and retains its full-page
  layout. Disabling the card store cannot revive the legacy shop URL.
- Admin supports enabling, editing the store URL, adding/removing/reordering
  amounts, validation, reset, pending save and retry after failed save.
- Only `card_store_setting.config` is written by the new admin form.
- The old quota-settings purchase-link editor now links to Card Store Payment.
  The legacy `TopUpLink` remains a fallback for installations without dedicated
  configuration, avoiding a second editable source of purchase links.
- Card Store Payment is the seventh and final tab inside Payment Gateway.
  The previous standalone URL redirects to `/system-settings/billing/payment#card-store`,
  and the quota-settings link opens the same tab. Narrow screens scroll the tab
  bar horizontally and bring the selected tab into view without page overflow.
- Switching gateway tabs retains both card store and existing gateway drafts.
  Card store controls write only its own configuration; existing gateway save
  controls keep their original behavior. Exactly one set of header actions is
  active. Forms are siblings, with no nested HTML forms.
- Existing gateway methods and compliance requirements remain protected.
- Frontend: 9 affected test files, 77 tests passed; typecheck and all 24 changed-file
  lint passed; protected-header-safe formatting and production build passed.
  New default-link and centralized-navigation regression cases were observed
  failing before the implementation and passing afterward.
  The full repository lint command still reports pre-existing errors outside
  the changed files; those unrelated modules were not modified.
- Backend: `go test ./controller ./setting/operation_setting -count=1` passed.
  No schema, query, ORM, database driver or billing calculation was changed.
- Browser checks passed on the production build at all three viewports, seven
  locales, and both themes. No application JavaScript errors were observed.
  Gateway checks cover the final tab position, absent sidebar item, legacy URL
  redirect, separate save controls, retained drafts, translated tab labels and
  visible selected tabs on narrow screens.
  An existing GitHub release-check request returned HTTP 403; it is unrelated
  to wallet purchase, redemption or card store settings.
- Native ARM64 image rebuilt; app container restarted and healthy, restarts 0.
- Using the actual locally stored card store configuration as the API fixture,
  the production frontend opened the real Catfk shop from a quick amount,
  preserved the entered code, loaded the real product list in the full-page
  iframe and returned to the wallet at all four viewports. Authentication and
  account responses were browser fixtures; no payment or real redemption was
  submitted. Backend configuration resolution is covered by the Go API tests.

## Component Reuse

The implementation reuses `TitledCard`, `SettingsSection`, `SettingsForm`,
`SettingsPageFormActions`, `EmptyState`, shared form controls and tooltips.
`integrations/payment-methods-visual-editor.tsx` was considered: it edits gateway
names/types/minimums rather than ordered code face values and product links.
The card store therefore has a feature-specific React Hook Form field array,
composed from the existing shared controls, without modifying gateway editors.

## Code Review Follow-up

Reviewed on 2026-10-30 across correctness, configuration consistency, gateway
isolation, link safety, accessibility, internationalization and request overhead.

Fixed findings:

1. A successful redemption was reported as a failure if the following account
   refresh failed. The redemption hook now returns the redemption API result;
   the wallet owns the separate account refresh. This also removes the duplicate
   account request after every successful redemption.
2. Compliance locking used pointer-event styling only, while header save actions
   were rendered through a portal outside that subtree. The gateway now makes
   the locked tab subtree inert, disables header save actions and card store
   controls, and checks the locked state before submitting either form. Server
   payment and redemption enforcement remains in place.
3. The mounted card store form ignored updated server configuration. A pristine
   form now follows updated settings, edited and reordered draft rows remain
   intact during a background refresh, and Reset restores the latest saved
   settings instead of the original mount values.
4. Purchase controls and the iframe used a looser URL check than the admin form.
   All three now share the card store link validator, rejecting incomplete
   HTTP URLs, embedded credentials and links longer than 2048 characters.
   Backend validation also rejects out-of-range URL ports.
5. Overlong product URLs exposed Zod's generic length error. They now use the
   existing link-validation translation key, available in all seven locales.
6. Wallet account loading silently ignored business failures and logged raw
   request errors. It now checks business success and uses the shared error
   handler without logging complete request objects.

Validation:

- Reproduced the compliance lock, stale settings, invalid links, duplicate account
  request and false redemption failure with failing regressions before fixes.
- 9 frontend test files, 88 tests passed. Typecheck passed for 1,416 files across
  2 projects. Lint passed for all affected TypeScript files, and protected-header
  formatting and production build passed.
- `go test ./controller ./setting/operation_setting -count=1` passed.
- `go test -race ./controller -run '^TestCardStore' -count=1` passed.
- Browser checks pass at 1440 x 1000, 390 x 844 and 320 x 740. Checks include
  keyboard exclusion from locked settings, disabled portal save actions,
  successful redemption despite a failed balance refresh, exactly one refresh,
  the existing purchase/redemption flow, seven locales and both themes.
- The same checks passed against the rebuilt production app on port 3000.
  The local ARM64 image was rebuilt and the app restarted: healthy, restarts 0.
- No billing calculation, schema, query, ORM or database-driver changes were
  made by this follow-up. Browser payment/redemption responses are fixtures;
  these checks do not claim a real payment or redemption was performed.

Reuse decision: the existing `useResetForm` resets all fields when defaults
change; `useSettingsForm` does the same and tracks per-field option updates.
Neither preserves ordered draft rows while atomically saving this single JSON
option. The feature therefore keeps its React Hook Form and field-array model,
with a local saved-value baseline, without changing shared hooks.

## Channel analysis | 2026-12-21

**Scope and evidence**

- Source visual truth: `/var/folders/2x/2hq5qz056656x27q916sm6xw0000gn/T/codex-clipboard-1a381043-1482-45a4-853d-460876145c77.png`
  (2367 x 973) and `/var/folders/2x/2hq5qz056656x27q916sm6xw0000gn/T/codex-clipboard-5c97404d-7751-4af5-a67e-8a0f52550522.png`
  (1905 x 119 right-hand header).
- Local production build: `http://127.0.0.1:33117/channel-analysis`.
  Authenticated administrator, Chinese, Chrome, 1x. The isolated SQLite
  preview uses 24 synthetic channels and 21,372 synthetic log rows through
  the real API. No upstream calls, production data or schema changes.
- Evidence directory: `/Users/liuyang/.codex/visualizations/2026/12/21/01a2965d-3161-7b41-b148-8791023b1f4a/`.
  Implementation: `by-model.png` (2367 x 973, model expanded, one selected
  child), `by-model-right.png` (scrolled), `compare-selected.png` (two rows),
  `desktop.png`, `dark.png`, `channels.png`, `from-card.png` (1440 x 940),
  `mobile.png`, `mobile-right.png` (390 x 844), `mobile-narrow.png` (320 x 740).
- Compared source above implementation in `compare-overview.png` (full
  viewport), `compare-focus.png` (aligned first columns and rows) and
  `compare-headers.png` (1905 x 119 crops from source and right-scrolled table).

**Findings**

- No open P0/P1/P2 issues. The reference is a content crop, whereas the
  implementation retains the application's sidebar, top bar and pagination.
  Data and names differ. The two requested axes replace the source's media
  tabs and provider nesting. The grid preserves the two-tier percentile
  header, compact rows, red/green extrema and blue selected-row treatment.
- The initial mobile view clipped the channel ID with its name. The final
  view keeps the ID visible, truncating only the name. The first column and
  header stay fixed while the grid scrolls; no document overflow at either
  mobile size. Updated indentation, row selection stripe and table corner
  radius after the first comparison.
- Verified card link with ID, reset, sidebar, tab switch, expansion, paging,
  comparison, sorting, grouped column hiding, toggles, refresh, combined
  model/channel filters, empty results and date preset. No uncaught browser
  exceptions. Unauthenticated analysis request returned HTTP 401.
- Reused the shared layout, date range picker, table rows, truncation,
  pagination and UI primitives. The shared table view does not provide
  mixed row-span headers or grouped percentile visibility, so header
  rendering and column controls are local to channel analysis.

**Verification**

Go 1.26.10, Bun 1.4.4. From `new-api/` with the Go toolchain on PATH and
the test DSNs supplied as environment variables (temporary credentials omitted):

```sh
go test -count=1 ./service ./model ./pkg/perf_metrics ./controller ./router
AUDIT_MYSQL_DSN="$AUDIT_MYSQL_DSN" AUDIT_POSTGRES_DSN="$AUDIT_POSTGRES_DSN" AUDIT_CLICKHOUSE_DSN="$AUDIT_CLICKHOUSE_DSN" go test -count=1 -v -run 'Test(ChannelAnalysis|LogExportDatabaseMatrix|ChannelStatusRoutes|ProcessChannelErrorUsesSnapshot)' ./controller ./router
GOARCH=arm64 GOOS=linux CGO_ENABLED=0 go build -o /private/tmp/newapi-analysis.hyM1KH/app .
git diff --check
```

All five packages and the focused matrix passed. SQLite 3.50.4, MySQL
8.4.9 (`127.0.0.1:33316`), PostgreSQL 16.16 (`127.0.0.1:35316`),
ClickHouse 25.8.33.6 (`127.0.0.1:39316`, separate log database).
The matrix exercised channel-name and model filtering, aggregation and
omission of raw log metadata. Test database containers were stopped.

From `new-api/web/`:

```sh
bun run test src/features/channel-analysis src/features/channels/components/__tests__ src/hooks/__tests__/sidebar-config.test.tsx --maxWorkers=3
bun run test src/features/channel-analysis src/features/channels/components/__tests__/table-refresh.test.tsx src/hooks/__tests__/sidebar-config.test.tsx
bun check -b
node_modules/.bin/oxlint -c .oxlintrc.json src/features/channel-analysis src/routes/_authenticated/channel-analysis src/features/channels/components/data-table-row-actions.tsx src/features/channels/components/__tests__/table-refresh.test.tsx src/hooks/use-sidebar-{data,config}.ts src/hooks/__tests__/sidebar-config.test.tsx
node_modules/.bin/oxfmt --check src/features/channel-analysis src/routes/_authenticated/channel-analysis src/features/channels/components/data-table-row-actions.tsx src/features/channels/components/__tests__/table-refresh.test.tsx src/hooks/use-sidebar-{data,config}.ts src/hooks/__tests__/sidebar-config.test.tsx
bun run build
node /Users/liuyang/.agents/skills/playwright-skill/run.js /var/folders/2x/2hq5qz056656x27q916sm6xw0000gn/T/playwright-test-channel-analysis.js
```

313 tests in 16 files passed, followed by 32 targeted tests after the
final lint adjustment. Type check, scoped lint/format, all seven locales,
production build and browser run passed. The async chunk containing the
analysis screen is 24,230 bytes (8,752 bytes gzipped).

**Limits and follow-up**

- Counts are logged attempts, not unique requests. Success rate excludes
  cancellations and client errors. Missing samples show a dash. Concurrency
  is historical and only uses attempts with precise start/end timestamps.
  RPM is the average across the selected interval. No live traffic or
  full-scale production-load benchmark was performed.
- Exact percentiles retain numeric observations for the requested interval
  (up to 31 days); screen pagination limits DOM rows, not server work.
  Profile production-sized queries before increasing that time limit.

final result: passed
