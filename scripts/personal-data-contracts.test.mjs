import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import test from 'node:test'

const root = dirname(dirname(fileURLToPath(import.meta.url)))
const migrations = join(root, 'internal', 'accounts', 'migrations')

function liveTables(files) {
  const tables = new Set()
  for (const sql of files) {
    for (const match of sql.matchAll(/\b(CREATE|DROP)\s+TABLE\s+(?:IF\s+(?:NOT\s+)?EXISTS\s+)?([a-z0-9_]+)/gi)) {
      if (match[1].toUpperCase() === 'CREATE') tables.add(match[2])
      else tables.delete(match[2])
    }
  }
  return tables
}

function migrationFiles() {
  return readdirSync(migrations).filter((name) => name.endsWith('.sql')).sort().map((name) => readFileSync(join(migrations, name), 'utf8'))
}

function namedTables(register) {
  return new Set([...register.matchAll(/`(sesame_[a-z0-9_]+)`/g)].map((match) => match[1]))
}

test('the personal data register names every table the migrations leave in place', () => {
  const register = readFileSync(join(root, 'PERSONAL-DATA.md'), 'utf8')
  const named = namedTables(register)
  const live = liveTables(migrationFiles())
  assert.match(readFileSync(join(root, 'internal', 'accounts', 'migrate.go'), 'utf8'), /CREATE TABLE IF NOT EXISTS sesame_schema_migrations/)
  live.add('sesame_schema_migrations')
  const missing = [...live].filter((table) => !named.has(table)).sort()
  assert.deepEqual(missing, [], `PERSONAL-DATA.md does not name ${missing.join(', ')}`)
  const gone = [...named].filter((table) => !live.has(table)).sort()
  assert.deepEqual(gone, [], `PERSONAL-DATA.md names tables no migration creates: ${gone.join(', ')}`)
})

test('the table scan follows creates and drops in order', () => {
  const tables = liveTables([
    'CREATE TABLE IF NOT EXISTS sesame_first (id TEXT);\nCREATE TABLE sesame_second (id TEXT);',
    'DROP TABLE IF EXISTS sesame_first;',
    'create table if not exists sesame_third (id text);',
  ])
  assert.deepEqual([...tables].sort(), ['sesame_second', 'sesame_third'])
})

function sourceFiles(dir) {
  return readdirSync(join(root, dir), { withFileTypes: true }).flatMap((entry) => {
    const relative = join(dir, entry.name)
    if (entry.isDirectory()) return sourceFiles(relative)
    return entry.name.endsWith('.go') ? [relative] : []
  })
}

test('the self-hosted server never touches the daily totals', () => {
  for (const file of [...sourceFiles(join('cmd', 'sesame-server')), ...sourceFiles(join('internal', 'selfhost'))]) {
    assert.doesNotMatch(readFileSync(join(root, file), 'utf8'), /daily_totals|DailyTotals/, `${file} names the daily totals`)
  }
})
