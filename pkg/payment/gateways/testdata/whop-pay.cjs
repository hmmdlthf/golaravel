// Pays (or subscribes, or saves a card) at a Whop sandbox checkout with a test
// card, as a customer would:
//   node whop-pay.cjs <checkout url> <card number> <return url prefix>
// Prints {"returned": "<url or empty>", "page": "<what the page says>"}.
// Needs playwright-core and Chrome (or playwright with its Chromium).
let pw, channel;
try { pw = require('playwright-core'); channel = 'chrome'; } catch { pw = require('playwright'); }
const [url, card, back] = process.argv.slice(2);

(async () => {
  const browser = await pw.chromium.launch({ channel });
  try {
    const page = await browser.newPage();
    let returned = '';
    page.on('request', (r) => { if (r.isNavigationRequest() && r.url().startsWith(back)) returned = r.url(); });
    await page.goto(url, { waitUntil: 'load', timeout: 30000 });

    // the card fields are three frames of Whop's card vault
    const vault = () => page.frames().filter((f) => f.url().includes('basistheory'));
    for (let i = 0; i < 40 && vault().length < 3; i++) await page.waitForTimeout(500);
    await page.waitForTimeout(2000);
    const digits = (v) => v.replace(/\D/g, '');
    const typeCard = async () => {
      for (const [label, value] of [['1234 1234 1234 1234', card], ['MM / YY', '1235'], ['CVC', '123']]) {
        let typed = false;
        for (const f of vault()) {
          const field = f.getByPlaceholder(label, { exact: true });
          if (!(await field.count())) continue;
          for (let i = 0; i < 4 && digits(await field.inputValue()) !== value; i++) { // a busy page loses keys
            await field.fill('');
            await field.click();
            await field.pressSequentially(value, { delay: 30 + 40 * i });
          }
          typed = digits(await field.inputValue()) === value;
        }
        if (!typed) throw new Error(`can't type in the card field "${label}"`);
      }
    };
    await typeCard();

    // every payment method has its own hidden copy of these fields
    const fill = async (name, value) => {
      for (const f of await page.locator(`[name="${name}"]`).all()) {
        if (!(await f.isVisible())) continue;
        if ((await f.evaluate((e) => e.tagName)) === 'SELECT') await f.selectOption(value);
        else await f.fill(value);
        return;
      }
    };
    await fill('name', 'Test Buyer');
    await page.getByText('Enter address manually').first().click({ timeout: 3000 }).catch(() => {});
    await page.waitForTimeout(800);
    await fill('country', 'US');
    await fill('line1', '1 Main St');
    await fill('city', 'New York');
    await fill('state', 'NY');
    await fill('postal_code', '10001');

    // paying, subscribing, starting a trial, saving a card
    const submit = page.getByRole('button', { name: /^(Pay|Subscribe|Get access|Continue)$/ }).last();
    const declined = page.getByText('could not be processed');
    const again = page.getByText(/card details are incomplete or invalid|status code 429/); // nothing was charged
    for (let n = 0; n < 4 && !returned; n++) {
      await submit.click({ timeout: 5000 });
      await page.waitForTimeout(1500);
      for (let i = 0; i < 60 && !returned && !(await declined.count().catch(() => 0)) && !(await again.count().catch(() => 0)); i++) await page.waitForTimeout(500);
      if (returned || !(await again.count().catch(() => 0))) break;
      await page.waitForTimeout(6000 * (n + 1));
      await typeCard();
    }
    const text = returned ? '' : (await page.locator('body').innerText()).replace(/\s+/g, ' ').slice(-400);
    console.log(JSON.stringify({ returned, page: text }));
  } finally {
    await browser.close();
  }
})().catch((e) => { console.error(e.message); process.exit(1); });
