import { dirname, join, resolve } from 'node:path'
import { checkInstallation } from './check.mjs'
import { startInstallation } from './start.mjs'
import { exclusive, installed, requireNode, validateFiles } from './shared.mjs'

async function main() {
  requireNode()
  const [action, ...extra] = process.argv.slice(2)
  const recover = action === 'recover-admin'
  if (recover ? extra.length !== 1 : extra.length || !['start', 'check'].includes(action)) {
    throw Error('用法为 bin/frigate start、bin/frigate check 或 bin/frigate recover-admin 用户名')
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
    await startInstallation({ ...info, prefix, release: join(prefix, 'current') }, recover ? [action, ...extra] : [])
  }
  // The installed service keeps the same lock as upgrades until the child exits.
  if (action !== 'check') await exclusive(prefix, action, run)
  else await run()
}

main().catch(err => {
  console.error('Frigate 启动或检查失败。' + err.message)
  process.exitCode = 1
})
