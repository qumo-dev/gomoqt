# @qumo/moq

[![JSR](https://jsr.io/badges/@qumo/moq)](https://jsr.io/@qumo/moq)

TypeScript/JavaScript implementation of Media over QUIC (MOQ Lite) for Deno (and
Node via JSR). It is the web/JS client counterpart to the Go implementation in
this repository.

## Overview

- Targets MOQ Lite over WebTransport
- Works with the Go server (`gomoqt`) for interop testing and browser clients
- Written for Deno first; Node/npm use is supported via JSR shim

## Installation

### Deno

Install from [JSR](https://jsr.io/@qumo/moq):

```bash
deno add jsr:@qumo/moq
```

Then import:

```typescript
import { Session } from "@qumo/moq";
```

### Node.js (npm via JSR)

```bash
npx jsr add @qumo/moq
```

## Usage (minimal)

```ts
import { connect } from "@qumo/moq";

const session = await connect("https://example.com/interop");
const [reader] = await session.subscribe("/broadcast", "video");
```

With several relays, most preferred first, `connectAny` opens the first one that
takes the session: a relay that refuses it (because it is full, say) or does not
answer in time is skipped.

```ts
import { connectAny } from "@qumo/moq";

const { session, url } = await connectAny([
	"https://relay-1.example.com/moq",
	"https://relay-2.example.com/moq",
]);
```

### When the relay sends GOAWAY

A relay going away sends GOAWAY, which calls `onGoaway` with the URI to move to, or an empty
string when it names none. The session stays as it is: the application decides where to go.
Leave the old session first, so a publisher is never live on two relays at once, then connect
where the URI says or where your own discovery says, and publish or subscribe again there:

```ts
async function join(urls: string[]): Promise<void> {
	const { session } = await connectAny(urls, {
		onGoaway: async (uri) => {
			await session.close();
			await join(uri !== "" ? [uri] : await findRelays()); // findRelays: your discovery
		},
	});
	await start(session); // your subscriptions and publications
}
```

`session.protocol` is the MOQ version the relay picked. A relay that speaks none of the versions
the client offers fails `connect` with a `ProtocolMismatchError` as the error's `cause`, naming
what was offered and what the relay picked: upgrade whichever side is behind.

## Development

This project uses Deno as its primary environment (TypeScript-native with built-in fmt/lint/test).

- Prerequisite: [Deno](https://deno.land/) v2.0 or later

Common tasks:

```bash
# Format code
deno task fmt      # or: deno fmt

# Lint code
deno task lint     # or: deno lint

# Run tests
deno task test     # or: deno test --allow-all

# Generate coverage
deno task coverage

# Generate HTML coverage report
deno task coverage:html
```

## Project Structure

```
moq-web/
├── deno.json         # Deno configuration
├── src/              # Source files
│   ├── mod.ts        # Main entry point
│   ├── **/*.ts       # Implementation
│   └── **/*_test.ts  # Tests (Deno convention)
```

## License

MIT
