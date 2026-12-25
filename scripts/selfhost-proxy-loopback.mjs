import { replaceOnce } from './selfhost-doc.mjs'

export function caddyOnLoopback(recipe) {
  return replaceOnce(recipe, '{$SESAME_HOST} {\n', '{$SESAME_HOST} {\n\tbind 127.0.0.1 [::1]\n', 'the Caddy site block')
}

export function nginxOnLoopback(recipe) {
  let config = recipe
  for (const [listen, loopback] of [
    ['listen 80;', 'listen 127.0.0.1:80;'],
    ['listen [::]:80;', 'listen [::1]:80;'],
    ['listen 443 ssl;', 'listen 127.0.0.1:443 ssl;'],
    ['listen [::]:443 ssl;', 'listen [::1]:443 ssl;'],
  ]) config = replaceOnce(config, listen, loopback, listen)
  return config
}
