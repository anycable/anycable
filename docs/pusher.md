# Pusher Compatibility

AnyCable supports the [Pusher Channels protocol](https://pusher.com/docs/channels/library_auth_reference/pusher-websockets-protocol/). You can connect existing Pusher clients to AnyCable and publish events with Pusher server SDKs. Check the [compatibility table](#supported-features) before migrating.

## Configuration

Set the application ID and key to enable Pusher compatibility mode. Configure a secret for private channels, presence channels, and the HTTP API.

- `--pusher_app_id` (or `ANYCABLE_PUSHER_APP_ID`): Pusher application ID
- `--pusher_app_key` (or `ANYCABLE_PUSHER_APP_KEY`): Pusher application key
- `--pusher_secret` (or `ANYCABLE_PUSHER_SECRET`): Pusher secret for signing (falls back to `--secret` if not specified)

This single-server example enables presence channels with the in-memory broker.

```sh
$ anycable-go --pusher_app_id=my-app-id --pusher_app_key=my-app-key --pusher_secret=my-secret --broker=memory

...
INFO 2025-01-20 12:00:00.000 INF Handle Pusher WebSocket connections at http://localhost:8080/app/my-app-key
INFO 2025-01-20 12:00:00.000 INF Handle Pusher API requests at http://localhost:8080/apps/my-app-id/
```

In the logs, you will see the Pusher WebSocket and HTTP API endpoints. Configure your Pusher client library and server-side SDKs accordingly.

### Presence channels

Presence channels require a [broker](./broker.md) with presence support. Add `--broker=memory` for a single server or use `--broker=redis` with AnyCable Pro for a multi-node deployment. Without a compatible broker, AnyCable logs a warning at startup and rejects presence subscriptions.

The subscription confirmation includes the joining user. AnyCable accepts string and numeric `user_id` values in `channel_data` and returns IDs as strings.

When a user first joins a channel, other subscribers see a `pusher:member_added` event in pusher-js. The joining socket doesn't receive its own event. Opening another tab for the same user doesn't trigger another join event.

When a user's last connection explicitly unsubscribes, pusher-js emits `pusher:member_removed` immediately for the other subscribers. If the connection drops without unsubscribing, AnyCable retains the membership until the [presence TTL](./presence.md) expires (`--presence_ttl`, 15 seconds by default). This gives the user time to reconnect without triggering a leave and rejoin.

### Restrict public channels

Pusher public channels are enabled by default, independently of `--public_streams`. Pusher channel names map directly to broker stream names. If you share a broker with Action Cable or Turbo Streams, a client that knows a stream name may be able to subscribe to it as a public Pusher channel.

- Use `--pusher_no_public_channels` (`ANYCABLE_PUSHER_NO_PUBLIC_CHANNELS=true`) to reject all public Pusher subscriptions. This takes precedence over the namespace setting.
- Use `--pusher_public_namespace=pub_` (`ANYCABLE_PUSHER_PUBLIC_NAMESPACE=pub_`) to allow only public channel names starting with the exact, case-sensitive prefix `pub_`. Publish and subscribe using the full name, such as `pub_news`. Reserve that prefix for public data across all applications sharing the broker.

In the `[pusher]` TOML section, the corresponding keys are `no_public_channels` and `public_namespace`.

Private and presence channels still require valid signatures. When a public subscription is denied, AnyCable sends a `pusher:subscription_error` event for that channel with status `403` and keeps the connection open.

### Dedicated API port

By default, the Pusher HTTP API is served on the same port as WebSocket connections. You can configure a separate port for the HTTP API using the `--pusher_api_port` option:

```sh
$ anycable-go \
  --pusher_app_id=my-app-id \
  --pusher_app_key=my-app-key \
  --pusher_secret=my-secret \
  --broker=memory \
  --pusher_api_port=8081

...
INFO Handle Pusher WebSocket connections at http://localhost:8080/app/my-app-key
INFO Handle Pusher API requests at http://localhost:8081/apps/my-app-id/
```

This is useful when you want to expose the HTTP API only within a private network while keeping WebSocket connections publicly accessible.

## HTTP API

AnyCable implements a subset of Pusher HTTP API for server-to-server communication. All API requests require authentication using the [Pusher signature scheme](https://pusher.com/docs/channels/library_auth_reference/rest-api/#authentication).

### Trigger events

**Endpoint:** `POST /apps/{app_id}/events`

Broadcast an event to one or more channels:

```sh
curl -X POST "http://localhost:8080/apps/my-app-id/events?auth_key=my-app-key&auth_timestamp=$(date +%s)&auth_version=1.0&body_md5=$(echo -n '{"name":"my-event","channel":"my-channel","data":"{}"}' | md5sum | cut -d' ' -f1)&auth_signature=<signature>" \
  -H "Content-Type: application/json" \
  -d '{"name":"my-event","channel":"my-channel","data":"{}"}'
```

We recommend using official Pusher server SDKs which handle authentication automatically.

To exclude a single connection from delivery, include its `socket_id` in the event. Other connections belonging to the same user still receive the event.

### Trigger a batch of events

Use `POST /apps/{app_id}/batch_events` to publish multiple events in one signed request. Each entry in the `batch` array can specify its own `socket_id`. In this example, only the first event excludes socket `1234.1234`.

```json
{
  "batch": [
    {"channel": "chat-1", "name": "message", "data": "{\"text\":\"Hello\"}", "socket_id": "1234.1234"},
    {"channel": "chat-2", "name": "message", "data": "{\"text\":\"Welcome\"}"}
  ]
}
```

### Get channel users

**Endpoint:** `GET /apps/{app_id}/channels/{channel_name}/users`

Retrieve the list of users subscribed to a presence channel:

```sh
curl "http://localhost:8080/apps/my-app-id/channels/presence-my-channel/users?auth_key=my-app-key&auth_timestamp=$(date +%s)&auth_version=1.0&auth_signature=<signature>"
```

**Response:**

```json
{
  "users": [
    {"id": "user-1"},
    {"id": "user-2"}
  ]
}
```

**Notes:**

- This endpoint only works with presence channels (channels prefixed with `presence-`)
- Returns `400 Bad Request` for non-presence channels
- Returns an empty list for unknown channels
- Returns `501 Not Implemented` if the broker lacks [presence support](#presence-channels)

The Ruby example connects to the local server configured above. If you use a [dedicated API port](#dedicated-api-port), replace `8080` with that port.

```ruby
require "pusher"

client = Pusher::Client.new(
  app_id: "my-app-id",
  key: "my-app-key",
  secret: "my-secret",
  host: "localhost",
  port: 8080,
  use_tls: false
)

response = client.channel_users("presence-my-channel")

response[:users].each do |user|
  puts "User ID: #{user['id']}"
end
```

## Client configuration

Both examples use pusher-js 8, which requires a `cluster` option even for a self-hosted server. The explicit `wsHost` and `wsPort` settings direct the WebSocket connection to AnyCable.

### JavaScript

```js
import Pusher from 'pusher-js';

const pusher = new Pusher('my-app-key', {
  cluster: 'mt1',
  wsHost: 'localhost',
  wsPort: 8080,
  forceTLS: false,
  disableStats: true,
  enabledTransports: ['ws', 'wss'],
});
```

### Laravel Echo

```js
import Echo from 'laravel-echo';
import Pusher from 'pusher-js';

window.Pusher = Pusher;

window.Echo = new Echo({
  broadcaster: 'pusher',
  key: 'my-app-key',
  cluster: 'mt1',
  wsHost: 'localhost',
  wsPort: 8080,
  forceTLS: false,
  disableStats: true,
  enabledTransports: ['ws', 'wss'],
});
```

## Compatibility

AnyCable doesn't aim to provide 100% compatibility with the current or future Pusher versions. The primary purpose of this compatibility layer is to allow applications to use AnyCable as a Pusher replacement and, optionally, gradually migrate to the AnyCable protocol to benefit from its features (such as [reliable streams](./reliable_streams.md)).

### Supported features

| Feature | Status | Notes |
|---------|--------|-------|
| Public channels | ✅ | [You can disable public channels or restrict them by prefix.](#restrict-public-channels) |
| Private channels | ✅ | Require a signed subscription |
| Presence channels | ✅ | [Presence channels require a broker with presence support.](#presence-channels) |
| Encrypted channels (`private-encrypted-*`) | ✅ | AnyCable relays the encrypted payload. Use [SDKs with encryption support](https://pusher.com/docs/channels/using_channels/encrypted-channels/). |
| Client events (whispers) | ✅ | Private and presence channels |
| `POST /events` | ✅ | Supports `socket_id` exclusion |
| `POST /batch_events` | ✅ | [You can exclude a socket for each event.](#trigger-a-batch-of-events) |
| `GET /channels/{channel}/users` | ✅ | Lists users in a presence channel |
| `GET /channels`, `GET /channels/{channel}` | ⚙️ | Unsupported (404) |
| Cache channels (`cache-*`) | ⚙️ | Treated as regular channels. No cached event or `pusher:cache_miss`. |
| User authentication (`pusher:signin`) | ⚙️ | Unsupported. Private and presence channel authorization still works. |
| Webhooks | ⏳ | Planned |
| Watchlist events | ❌ | Not planned |
