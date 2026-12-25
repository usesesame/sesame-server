import { createConnection, createServer } from 'node:net'

export function smtpBridge(destination, timeout, grace = 8_000) {
  const clients = new Set()
  const server = createServer(client => {
    clients.add(client)
    const engine = createConnection(destination)
    function close() {
      clients.delete(client)
      client.destroy()
      engine.destroy()
    }
    for (const socket of [client, engine]) {
      socket.setTimeout(timeout, close)
      socket.on('error', close)
      socket.on('close', close)
    }
    client.pipe(engine).pipe(client)
  })
  server.maxConnections = 32
  server.drain = () => {
    if (!server.listening) return
    const deadline = setTimeout(() => {
      for (const client of clients) client.destroy()
    }, grace)
    server.close(() => clearTimeout(deadline))
  }
  return server
}

if (import.meta.main) {
  const bridge = smtpBridge({ host: 'mail-engine', port: 25 }, 120_000)
  process.on('SIGTERM', bridge.drain)
  process.on('SIGINT', bridge.drain)
  bridge.listen(2525, '0.0.0.0')
}
