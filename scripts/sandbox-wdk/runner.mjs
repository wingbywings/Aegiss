import { redactSecrets, runRequest } from './wdk-wallet.mjs'

// No command-line overrides or fallback to the Bash-facing CLI.
try {
  let raw = ''
  process.stdin.setEncoding('utf8')
  for await (const chunk of process.stdin) {
    raw += chunk
    if (raw.length > 65536) throw Error('Request too large')
  }
  process.exit(await runRequest(JSON.parse(raw)))
} catch (err) {
  const detail = redactSecrets(err?.message || String(err)).trim().slice(0, 400)
  console.error(JSON.stringify({ error: detail || 'WDK runner rejected the request' }))
  process.exit(1)
}
