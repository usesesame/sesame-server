import { setTimeout as delay } from 'node:timers/promises'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

export function checkDelivery(listeners, routes, smtpLoopback = false) {
  const http = listeners.find(item => item.name === 'http')
  if (listeners.length !== (smtpLoopback ? 2 : 1) || !http || http.protocol !== 'http' ||
      Object.keys(http.bind).length !== 1 || http.bind['[::]:8080'] !== true) throw new Error()
  if (smtpLoopback) {
    const smtp = listeners.find(item => item.name === 'smtp')
    if (smtp?.protocol !== 'smtp' || smtp.useTls !== false || smtp.implicitTls !== false ||
        Object.keys(smtp.bind).length !== 1 || smtp.bind['[::]:25'] !== true) throw new Error()
  }
  const local = routes.find(route => route.name === 'local')
  const relay = routes.find(route => route.name === 'mx')
  if (routes.length !== 2 || local?.['@type'] !== 'Local' || relay?.['@type'] !== 'Relay' ||
      relay.host !== '127.0.0.1' || relay.port !== 1) throw new Error()
}

let step = 'reading the settings'
async function configure() {
  const { desiredObjects, readSettings, RegistryClient } = await import('./provision.mjs')

  const args = process.argv.slice(2)
  const smtpLoopback = args.length === 1 && args[0] === '--smtp-loopback'
  if (args.length && !smtpLoopback) throw new Error('Invalid settings')
  const domain = process.env.SESAME_MAIL_PRIMARY_DOMAIN
  const { settings, problems } = readSettings({
    SESAME_MAIL_ADMIN_URL: 'http://127.0.0.1:8080',
    SESAME_MAIL_SETUP_PASSWORD: process.env.SESAME_MAIL_SETUP_PASSWORD,
    SESAME_MAIL_PRIMARY_DOMAIN: domain,
    SESAME_MAIL_HOSTNAME: 'mx1.' + domain,
    SESAME_MAIL_ORIGIN: 'https://mail.' + domain + ':8443',
    SESAME_OIDC_ISSUER: 'https://api.' + domain + ':8443',
    SESAME_MAIL_DIRECTORY_URL: 'https://api.' + domain + ':9443',
    SESAME_MAIL_INTERNAL_SECRET: process.env.SESAME_MAIL_INTERNAL_SECRET,
    SESAME_MAIL_HTTP_PORT: '8080',
    SESAME_SMTP_RELAY_HOST: '127.0.0.1',
    SESAME_SMTP_RELAY_PORT: '1',
  })
  if (problems.length) throw new Error('Invalid settings')
  const desired = desiredObjects(settings)
  const client = new RegistryClient(settings)
  step = 'connecting to the engine'
  for (let attempt = 1; ; attempt++) {
    try {
      await client.connect()
      break
    } catch (error) {
      if (attempt === 60 || error.cause?.code !== 'ECONNREFUSED') throw error
      await delay(1000)
    }
  }

  step = 'setting the spam filter'
  await client.updateSingleton('SpamSettings', desired.spam)
  step = 'setting the mail domain'
  const defaultDomainId = await client.upsert('Domain', item => item.name === domain, desired.domains[0])
  await client.updateSingleton('SystemSettings', { ...desired.system, defaultDomainId })
  step = 'configuring sign-in'
  const directoryId = await client.upsert('Directory', item => item['@type'] === 'Oidc', desired.directory)
  await client.updateSingleton('Authentication', { directoryId })
  step = 'setting up delivery checks'
  await client.upsert('MtaHook', item => item.url === desired.hook.url, desired.hook)
  for (const hook of await client.all('MtaHook')) {
    if (hook.url !== desired.hook.url) await client.set('MtaHook', { destroy: [hook.id] })
  }
  step = 'configuring HTTP'
  await client.updateSingleton('Http', desired.http)
  step = 'configuring logs'
  await client.upsert('Tracer', item => item['@type'] === 'Log', desired.tracer)
  step = 'configuring the listeners'
  const listeners = desired.listeners.filter(item => item.name === 'http' || (smtpLoopback && item.name === 'smtp'))
  for (const listener of listeners) {
    if (listener.name === 'smtp') listener.useTls = false
    await client.upsert('NetworkListener', item => item.name === listener.name, listener, { immutable: ['name'] })
  }
  for (const item of await client.all('NetworkListener')) {
    if (!listeners.some(listener => listener.name === item.name)) await client.set('NetworkListener', { destroy: [item.id] })
  }
  step = 'configuring the routes'
  for (const route of desired.routes) {
    const existing = (await client.all('MtaRoute')).find(item => item.name === route.name)
    if (existing && existing['@type'] !== route['@type']) await client.set('MtaRoute', { destroy: [existing.id] })
    await client.upsert('MtaRoute', item => item.name === route.name, route, { immutable: ['name'] })
  }
  step = 'checking the listeners and routes'
  checkDelivery(await client.all('NetworkListener'), await client.all('MtaRoute'), smtpLoopback)
  step = 'configuring network lookups'
  await client.updateSingleton('Asn', { '@type': 'Resource', asnUrls: {}, geoUrls: {} })
  await client.updateSingleton('Asn', desired.asn)
  step = 'disabling engine applications'
  for (const item of await client.all('Application')) {
    if (item.enable) await client.set('Application', { update: { [item.id]: { enable: false } } })
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  configure().catch(() => {
    console.error('Mail setup failed while ' + step + '.')
    process.exitCode = 1
  })
}
