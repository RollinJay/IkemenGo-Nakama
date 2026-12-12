# Cloudflare's relay for friends' rooms

Players who hide their IP address, or cannot be connected to directly, reach each other through [Cloudflare's TURN service](https://developers.cloudflare.com/realtime/turn/), which has a location near almost everybody. Cloudflare wants a password from each of them, made with a key that nobody else may have. This small service keeps the key, and gives `nakama-room` the passwords. It runs at Cloudflare too (a Worker), so it needs no computer of yours.

Without it, or when it is down, rooms use Yggdrasil.

## What it costs

Nothing, as long as the limits below hold: [the first 1,000 GB of a month are free](https://developers.cloudflare.com/realtime/sfu/pricing/), then $0.05 for each GB. The service itself fits Cloudflare's free plan.

Anyone can ask it for a password, since the programs are open source. So every five minutes it looks at how much was used:

| Setting in `wrangler.jsonc` | What happens |
|---|---|
| `LIMIT_GB`: 800 | From this much in a month on, there are no new passwords, and those that are out stop working, until the next month |
| `EACH_GB`: 20 | A password used for more than this stops working |
| `DAILY`: 2000 | Passwords a day |
| `HOURLY`: 60 | Passwords an hour for one address (the host of a community's room gets one for each guest) |

When it cannot find out how much was used, it gives none. Cloudflare's numbers are a little behind, which is what the 200 GB between 800 and 1,000 are for. They count this account's TURN use; if the account uses Cloudflare's SFU too, which shares the 1,000 GB, lower `LIMIT_GB`.

## Setting it up

### From the games (a community's own relay)

Play with friends > *Your community's own relay...* (COMMUNITY RELAY in IKEMEN GO) does it all with one API token: make it under **My Profile > API Tokens > Create Token > Create Custom Token**, with these permissions for the account, and paste it there.

| Permission | For |
|---|---|
| *Account*, *Workers Scripts*, *Edit* | Putting the service on the account |
| *Account*, *Cloudflare Realtime*, *Edit* | Making its TURN key |
| *Account*, *Account Analytics*, *Read* | Reading how much was used (the service keeps the token for this) |

`nakama-room relay` then does steps 2 to 4 below through Cloudflare's API, as a Worker named `nakama-room-relay`, and the game keeps its address. The game's rooms, and the guests in them, use it. Setting it up again makes a new key for the TURN server; the game asks whether to remove the old ones, which the relay no longer uses (doing so may cut off matches going through it right now). To stop, delete the Worker in the dashboard, its keys under **Realtime > TURN Server**, and the token under API Tokens.

### By hand (a build's shared relay)

It needs [Node.js](https://nodejs.org/) 22 or newer.

1. **Account.** Sign up at [dash.cloudflare.com](https://dash.cloudflare.com/sign-up). Copy the **Account ID** from the account's home page.
2. **TURN key.** In the dashboard, **Realtime > TURN Server > Create**. Copy its **Turn Token ID** and **API Token**: the second is only shown once.
3. **A token to read the usage.** **My Profile > API Tokens > Create Token > Create Custom Token**, with the one permission *Account*, *Account Analytics*, *Read*. Copy it.
4. Run `sh setup.sh` in this folder. It downloads Cloudflare's program `wrangler`, and asks you to sign in and to paste the four values.
5. Put the address that it prints, `https://nakama-room-turn.….workers.dev/`, into `defaultTurn` in `../turn.go`, and build the programs. To try it first: `nakama-room host -turn <address>`. This fork's own service is already there; a copy that others build and give out should have a service of its own.

Never put the four values in a file here, or in a message to anyone.

## What it knows of players

Cloudflare sees the addresses of those who use it, as any web site does. The service keeps an address in memory for an hour at most, to count passwords, and writes none down. Nobody on the way can read what the players send: it is sealed.

## Tests

`node --test worker.test.mjs`

## Good to know

Cloudflare limits how often one internet address may open a relay connection: a couple at once, then about one every 15 to 20 seconds, sometimes longer. Players in homes of their own open one per room and do not notice. Several players behind one address (some mobile and satellite providers), or tests with many players on one computer, may begin by Yggdrasil, and move to Cloudflare a few seconds later.
