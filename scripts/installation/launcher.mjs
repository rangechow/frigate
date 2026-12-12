import { dirname, join, resolve } from 'node:path'
import { checkInstallation } from './check.mjs'
import { startInstallation } from './start.mjs'
import { exclusive, installed, requireNode, validateFiles } from './shared.mjs'

async function main() {
  requireNode()
  const [action, ...extra] = process.argv.slice(2)
  if (extra.length || !['start', 'check'].includes(action)) {
    throw Error('用法为 bin/frigate start 或 bin/frigate check')
  }
  const release = dirname(import.meta.dirname)
  const prefix = resolve(release, '../..')
  const run = async () => {
    const info = installed(prefix)
    if (info.release !== release || info.node !== process.execPath) {
      throw Error('当前版本或 Node.js 路径已变化，请重新运行安装入口')
    }
    validateFiles(release)
    console.log('Frigate ' + info.version)
    if (action === 'check') return checkInstallation(info)
    await startInstallation({ ...info, prefix, release: join(prefix, 'current') })
  }
  // The installed service keeps the same lock as upgrades until the child exits.
  if (action === 'start') await exclusive(prefix, 'start', run)
  else await run()
}

main().catch(err => {
  console.error('Frigate 启动或检查失败。' + err.message)
  process.exitCode = 1
})
