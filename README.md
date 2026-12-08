# InboxFlit backend

InboxFlit is a receive-only temporary inbox API. Each inbox has a random address and a separate bearer token. Inboxes and their messages expire 24 hours after inbox creation. Messages are available as plain text. Attachments are ignored, and incoming raw messages are limited to 1 MiB.

## Run locally

Install Go 1.24 or newer. The SQLite driver is pure Go.

```sh
export INBOUND_SECRET="$(openssl rand -hex 32)"
go run .
```

The service listens on `127.0.0.1:8080`. Set `LISTEN_ADDR`, `DB_PATH`, or `MAIL_DOMAIN` to override the defaults of `127.0.0.1:8080`, `inboxflit.db`, and `inboxflit.com`.

## Inbox API

| Method and route | Result |
|---|---|
| `POST /api/inboxes` | Creates an inbox and returns `address`, `token`, and `expiresAt`. |
| `GET /api/inbox/messages` | Lists up to 50 message summaries. Pass `?before=<last-id>` for older messages. |
| `GET /api/inbox/messages/{id}` | Returns the message summary and plain-text `body`. |
| `POST /api/inbound` | Accepts raw MIME email with an SMTP recipient in `X-Envelope-To`. |

Use `Authorization: Bearer <token>` for inbox reads. Use the separate `INBOUND_SECRET` as the bearer credential for inbound requests. Render message bodies as text in the frontend.

## Send a test message

Create an inbox with `curl -X POST http://127.0.0.1:8080/api/inboxes`, then set `ADDRESS` and `TOKEN` to the returned values. Run the commands from a shell holding the same `INBOUND_SECRET`.

```sh
printf 'From: Demo <demo@example.test>\r\nSubject: Hello InboxFlit\r\n\r\nTest message.\r\n' |
  curl -i http://127.0.0.1:8080/api/inbound \
    -H "Authorization: Bearer $INBOUND_SECRET" \
    -H "X-Envelope-To: $ADDRESS" \
    -H 'Content-Type: message/rfc822' \
    --data-binary @-

curl http://127.0.0.1:8080/api/inbox/messages -H "Authorization: Bearer $TOKEN"
```

## Receive real email

Deploy one Go instance behind HTTPS with a persistent volume for SQLite. Set `MAIL_DOMAIN` to your receiving domain and protect the public inbox creation route with an edge rate limit. Deploy [the email adapter](cloudflare/worker.js) as a Cloudflare Worker, provide `INBOUND_URL` (the HTTPS URL ending in `/api/inbound`) and the matching `INBOUND_SECRET` as a Worker secret. Enable Cloudflare Email Routing and send the domain's catch-all to that Worker. Point your domain's MX records to Cloudflare as directed in its dashboard.

## Run the web app

From the project root, run `npm --prefix frontend ci` and `npm --prefix frontend run build`. Use Node.js 22.12 or newer. Then start the backend from its directory with the frontend build enabled:

```sh
cd backend
export INBOUND_SECRET="$(openssl rand -hex 32)"
FRONTEND_DIR=../frontend/dist go run -buildvcs=false .
```

Open http://127.0.0.1:8080 and create an inbox. Copy its email address to use the sample inbound request above. Refresh the inbox or wait for the next automatic check. The private link opens the same inbox until it expires. Its access token is in the URL fragment and sent to the API in the Authorization header.

For local environment files, copy each project’s `.env.example` to `.env`. Set `INBOUND_SECRET` in the backend file and start Go from the backend directory. Go and Vite load their respective `.env` files automatically. Exported environment variables take precedence.

For frontend development with live reload, run `npm --prefix frontend run dev` from the project root while the Go API listens on port 8080. Vite proxies requests to the API. Set `INBOXFLIT_API` when using a different API origin.

## Deploy on Railway

Deploy from the repository root so Railway uses the root `Dockerfile`. It builds the React frontend and builds the Go binary with the pure-Go SQLite driver. Remove any previous Go-only build or start command overrides so the Dockerfile handles both steps.

Attach a persistent volume at `/data` and use a single replica. The image stores SQLite at `/data/inboxflit.db` and serves the built frontend from `/app/frontend`. Set `INBOUND_SECRET` and `MAIL_DOMAIN` on the Railway service. Leave `LISTEN_ADDR` unset so Go binds to `0.0.0.0` using `PORT`. Generate a public HTTPS domain in Railway and use it for the Cloudflare Worker's `INBOUND_URL`, with `/api/inbound` appended.
