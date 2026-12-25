import { spawnSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const repositoryRoot = dirname(dirname(fileURLToPath(import.meta.url)))
const everyPackage = './...'

const partPatterns = {
  httpapi: /\/internal\/httpapi(?:\/|$)/,
  selfhost: /\/internal\/selfhost(?:\/|$)/,
}

export const raceParts = [...Object.keys(partPatterns), 'other']

export function partOf(goPackage) {
  return Object.keys(partPatterns).find((part) => partPatterns[part].test(goPackage)) ?? 'other'
}

export function racePartArguments(raceScript, packages, part) {
  if (!raceParts.includes(part)) throw new Error(`Name one race part: ${raceParts.join(', ')}.`)
  const words = raceScript.split(' ')
  if (words.at(-1) !== everyPackage || words[0] !== 'node') throw new Error('test:race must run node and end with ./... so its parts can cover the same packages.')
  const selected = packages.filter((goPackage) => partOf(goPackage) === part)
  if (selected.length === 0) throw new Error(`The ${part} race part holds no packages.`)
  return [...words.slice(1, -1), ...selected]
}

export function listPackages() {
  const result = spawnSync('go', ['list', everyPackage], { cwd: repositoryRoot, encoding: 'utf8' })
  if (result.error) throw result.error
  if (result.status !== 0) throw new Error(`go list failed: ${result.stderr.trim()}`)
  return result.stdout.trim().split(/\r?\n/)
}

function run(part) {
  const { scripts } = JSON.parse(readFileSync(join(repositoryRoot, 'package.json'), 'utf8'))
  const result = spawnSync(process.execPath, racePartArguments(scripts['test:race'], listPackages(), part), { cwd: repositoryRoot, stdio: 'inherit' })
  if (result.error) throw result.error
  return result.status ?? 1
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    process.exitCode = run(process.argv[2])
  } catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
