#!/bin/sh
# Puts the service on your Cloudflare account. See README.md first.
set -e
cd "$(dirname "$0")"
wrangler() { npx --yes wrangler@4 "$@"; }

echo "1. Sign in to Cloudflare, in the browser window that opens."
wrangler login

echo
echo "2. Putting the service on your account. If it asks for a workers.dev"
echo "   name, choose one: players' programs will connect to it, so do not"
echo "   use your own name."
wrangler deploy

echo
echo "3. Four values from your Cloudflare dashboard. What you paste does not"
echo "   show, and goes to Cloudflare only."
for secret in \
	"ACCOUNT_ID:Account ID" \
	"TURN_KEY_ID:Turn Token ID" \
	"TURN_KEY_TOKEN:API Token of the TURN key" \
	"ANALYTICS_TOKEN:the token that reads Account Analytics"; do
	echo
	echo "   ${secret#*:}"
	wrangler secret put "${secret%%:*}"
done

echo
echo "Done. Open the https://nakama-room-turn....workers.dev address from step 2"
echo "in your web browser: after a minute or so it says {\"ready\":true}."
