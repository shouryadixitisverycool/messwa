<h1 align="center">messwa</h1>

https://github.com/user-attachments/assets/107ab4a0-863f-4523-b529-6bed57d61672

messwa sells your spare IIIT Hyderabad mess meals from your own WhatsApp while you do something else. Set it up once with your mess API key, your WhatsApp, your UPI ID, and a schedule. After that, it posts your offers in the mess WhatsApp groups, haggles with buyers in DMs, checks payment, fetches your meal QR from the mess portal, sends it, and pings you when the meal sells or when something needs you.

## How it works

### Set up once

If someone already hosts messwa for your hostel or friend group, open their link and sign up. A setup chat walks you through five quick steps:

1. Paste your mess API key from the IIIT mess portal so messwa can read your registered meals and fetch your meal QR.
2. Link your WhatsApp as a companion device using a phone pairing code or a QR scan. Linking sends no messages.
3. Pick the mess WhatsApp groups to post in, in the order you want messwa to try them.
4. Choose whether messwa closes sales for you or hands buyers to you on first reply, and whether saved contacts can buy or stay with you.
5. Add your UPI ID, or upload a picture of your UPI QR so messwa reads it out.

Tap "Ask the admins" at the end of the chat. Once an admin approves your account, you land on Home with a short interactive welcome tour that runs a fake practice sale and posts nothing for real.

### On a normal day

Open the Sell tab to plan ahead. Tap any upcoming registered meal on the four-week calendar, set your lowest and opening prices, and tap Schedule, or turn on Pick several to schedule a whole week in one go. For meals you skip every week, tap + Rule to add a recurring rule with either a fixed price range or percentages of that mess's recent market median.

Once scheduled, close the tab. By default, messwa posts the offer 15 minutes before serving starts, never before the previous meal ends. While a sale runs, Home shows a live card with every buyer's offer on your price bar so you can watch, edit prices, mute one buyer, mark a buyer paid with Sold · send QR, or stop selling at any time.

## What it does on its own and when it pings you

During an active sale, messwa handles the routine work:

- Posts your offer in your picked groups, spaced out and coordinated with other accounts on the same server so offers do not collide.
- Reposts in a group if the offer gets buried under 10 new messages or 3 competing listings for the same mess and meal, at least 5 minutes apart and never in the last 15 minutes.
- Privately replies to open buy posts in those groups that match your meal, mess, and diet.
- Haggles with up to 10 buyers at once in DMs, opening at your highest price and never going below your lowest. Turn on Smart haggle in Settings to hold at the meal's median price and drop toward your floor only in the last 2 hours.
- Lets buyers who agree pay one at a time so two people never think they have the same meal. It accepts WhatsApp Pay and, when you have a UPI ID set, sends a UPI QR for the exact price and checks payment screenshots.
- Fetches the live QR from the mess portal, sends it to the buyer, marks every group copy sold with a checkmark reaction, and tells waiting buyers the meal is gone.

Turn on Autopilot on a sale or recurring rule if you never want a buyer waiting on you. Autopilot skips anyone who goes below your floor, asks to pay another way, or sends a reply or screenshot the bot cannot read.

When something does need a human, it lands under Needs you on Home and sends an alert. That covers refunds when a buyer pays late or twice, buyers parked waiting for your reply, WhatsApp Pay notices where WhatsApp hid the amount, uncertain QR sends, failed posts or schedules, broken rules, and WhatsApp going offline. Under Settings, turn on Web Push alerts on your phone, WhatsApp "Message Yourself" alerts, or both, and set quiet hours. Only refund alerts break through quiet hours. Web Push also delivers live progress updates during a sale, 30-minute reminders before an unsold meal, and sold alerts.

## Privacy

- Your WhatsApp stays a companion device. messwa never sends read receipts or online presence, so unread badges and phone notifications behave normally.
- messwa drops every message from non-mess groups on arrival. Only configured mess groups enter the shared market board, and messwa prunes group logs after 14 days.
- messwa never stores DM text from saved contacts. It deletes DM text from unsaved numbers after 24 hours by default, and you can change that retention under Settings > Advanced.
- messwa encrypts your mess API key at rest with AES-256-GCM using `MESSWA_SECRET_KEY` and never shows it again. Each user's WhatsApp session, sales, and settings live in their own SQLite database under `state/user-ID/`.
- messwa posts only to the groups you picked and DMs only people who replied to your offer or posted that they want that meal. Set buyers to "Not my contacts" in Settings to keep friends out of bot DMs.

## Running your own server

You need Docker and Docker Compose, or Go 1.27 to build a binary with `go build -o messwa .`. The steps below use Docker. The binary takes the same commands (`./messwa user add -admin NAME`, then `login`, `groups` and `run`), but it doesn't read `.env`, so export the variables in your shell first:

```sh
set -a; . ./.env; set +a
```

1. Copy the example config and create a `.env` file with a 32-byte encryption key:

```sh
cp config.example.toml config.toml
echo "MESSWA_SECRET_KEY=$(openssl rand -hex 32)" > .env
mkdir -p state
```

2. Create the first admin account, link its WhatsApp, and print its group JIDs:

```sh
docker compose run --rm messwa user add -admin NAME
docker compose run --rm messwa login --user NAME
docker compose run --rm messwa groups --user NAME
```

3. Paste the mess group JIDs into `groups = [...]` in `config.toml`, then start the server:

```sh
docker compose up -d
```

Open the dashboard at `http://127.0.0.1:8767` and sign in. Other students can sign up on the login page, link their own WhatsApp during the welcome chat, and wait for you to approve them on the Account page or with `messwa user approve NAME`. If a member forgets their password, an admin can reset it on the Account page. Admins can adjust meal times, messes, and sold rules later on App settings.

Environment variables you can put in `.env`:

| Variable | Purpose |
| --- | --- |
| `MESSWA_SECRET_KEY` | Required 64-char hex key for encrypting stored mess API keys. |
| `GEMINI_API_KEY` | Optional key so Gemini vision models read UPI screenshots for amount, payee, status, and UTR. Without it, any image sent during payment counts as paid. |
| `MESS_API_URL` | Optional override for `https://mess.iiit.ac.in/api`. |
| `MESSWA_MCP_TOKEN` | Optional shared bearer token for MCP on the first admin account. |

The dashboard listens on `127.0.0.1:8767` and refuses to bind public or wildcard addresses. Put it on a private LAN IP, a Tailscale IP, or behind a reverse proxy. Set `public_url` under `[dashboard]` and `subject` under `[push]` in `config.toml` if you want clickable links in alerts and Web Push on Apple devices. The MCP server and `/healthz` listen on `127.0.0.1:8766`.

## Extras

- **Buy tab.** Merges and deduplicates offers across all configured mess groups into one board, with filters for mess, meal, diet, price, and people looking to buy, plus a Market pulse strip showing how fast each mess is moving. Tap a listing to open a WhatsApp chat with the seller. messwa sends nothing for you on the Buy side.
- **Extras and friends' meals.** From the Sell tab you can sell registered meal extras on their own or sell a meal on behalf of a friend without mixing it into your monthly earnings jar.
- **Custom wording and Beeper.** Under Settings > Advanced you can rewrite every message the bot sends with placeholders like `{price}` and `{meal}`, or turn on Beeper Desktop links if `[dashboard] beeper_db` is configured.
- **MCP for AI assistants.** Create per-user bearer tokens on the Account page to connect Claude Code or another MCP client to `/mcp`. Read-only tools work out of the box; starting sell tasks over MCP is off by default until you turn it on under Settings > Advanced.

## Known limits

- Anyone can fake a payment screenshot. Even with `GEMINI_API_KEY` checking the amount, payee name, and 12-digit UTR, check your UPI app after a screenshot sale because you cannot take back a sent meal QR.
- WhatsApp companion devices can log out on their own, and automated messaging goes against WhatsApp's terms of service. Use it at your own risk.
- The server needs network access to `mess.iiit.ac.in`, or a reachable `MESS_API_URL`, to read registrations and fetch meal QRs.
- WhatsApp "Message Yourself" alerts arrive as synced self-messages, so phones often skip the notification banner and sound. Turn on Web Push on your phone for real pings. On iOS, add the site to your Home Screen first so Safari allows Web Push.
- Linked devices sometimes receive WhatsApp Pay messages with the amount stripped out. messwa asks your phone for the full message for up to 40 seconds. If it stays unreadable and you leave the setting on, it sends the QR and puts a Check payment card on Home.
