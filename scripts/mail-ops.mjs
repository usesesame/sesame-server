import { backup, restore } from './mail-backup.mjs'
import { CheckError, disable, doctor, locked } from './mail-runtime.mjs'

const [command, ...args] = process.argv.slice(2)
try {
  if (command === 'doctor' && !args.length) {
    await locked(() => doctor())
    console.log('Mail routes, keys and storage passed.')
  } else if (command === 'check-network' && !args.length) {
    await locked(() => doctor({ names: true }))
    console.log('Local Mail names and routes passed.')
  } else if (command === 'disable' && !args.length) {
    await locked(disable)
    console.log('Mail disabled. Settings and storage kept.')
  } else if (command === 'backup' && args.length === 2) {
    console.log(await locked(() => backup(...args)))
  } else if (command === 'restore' && args.length === 3) {
    await restore(...args)
    console.log('Mail restored. Run start-mail.mjs.')
  } else {
    throw new Error()
  }
} catch (error) {
  console.error(error instanceof CheckError ? error.message : 'Mail operation failed.')
  process.exitCode = 1
}
