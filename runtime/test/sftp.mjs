// A single in-memory fixture. No OS ssh client, real accounts, filesystem
// access, port forwarding, command execution or TTY handling on this server.
import { createRequire } from 'node:module'
import { once } from 'node:events'
import { createHash, randomUUID } from 'node:crypto'
import { mkdirSync, realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const { Server, utils } = createRequire(import.meta.resolve('dsh-remote'))('ssh2')
const { STATUS_CODE, OPEN_MODE } = utils.sftp

export async function readOnlyMirror(t, { home, dir }) {
  const host = '127.0.0.1', username = 'fixture', password = randomUUID()
  const keys = utils.generateKeyPairSync('ed25519')
  const fingerprint = createHash('sha256').update(utils.parseKey(keys.public).getPublicSSH()).digest('base64')
  const directory = '/srv/fixture', file = directory + '/sample.txt'
  const marker = randomUUID()
  const content = Buffer.from('FROM_SFTP_' + marker)
  const ops = []
  const server = new Server({hostKeys:[keys.private]}, client => {
    client.on('error', () => {}).on('authentication', auth => {
      if (auth.method === 'password' && auth.username === username && auth.password === password) auth.accept()
      else auth.reject(['password'])
    }).on('ready', () => client.on('session', acceptSession => {
      const session = acceptSession()
      session.on('exec', (_, reject) => reject()).on('sftp', accept => {
        const stream = accept()
        const stat = (id,path) => {
          ops.push(['stat',path])
          if (path !== directory && path !== file) return stream.status(id,STATUS_CODE.NO_SUCH_FILE)
          stream.attrs(id, {mode:path === directory ? 0o40555 : 0o100444, size:path === directory ? 0 : content.length,
            uid:1,gid:1,atime:1,mtime:1})
        }
        stream.on('STAT', stat).on('LSTAT', stat).on('FSTAT', id=>stat(id,file))
        stream.on('OPEN',(id,path,flags)=>{
          ops.push(['open',path])
          if(path === file && flags === OPEN_MODE.READ) stream.handle(id, Buffer.from([1]))
          else stream.status(id,STATUS_CODE.NO_SUCH_FILE)
        })
        stream.on('READ',(id,handle,offset,len)=>{
          if(handle[0] !== 1 || offset >= content.length) return stream.status(id,STATUS_CODE.EOF)
          ops.push(['read',file])
          stream.data(id,content.subarray(offset,offset+len))
        })
        stream.on('CLOSE',id=>stream.status(id,STATUS_CODE.OK))
      })
    }))
  })
  server.listen(0, host)
  await once(server,'listening')
  t.after(()=>server.close())
  const {port} = server.address()
  const registry=join(home,'remote-workspaces')
  mkdirSync(home,{mode:0o700})
  const mirror=join(registry,'loopback','work')
  mkdirSync(mirror,{recursive:true,mode:0o700})
  function write(path,value) { writeFileSync(path,JSON.stringify(value),{mode:0o600}) }
  write(join(registry,'machines.json'),{list:[{id:'fixture',host,port,username,password,hostKeyMode:'verify',backend:'native'}]})
  write(join(registry,'known_hosts.json'),{[host+':'+port]:{fingerprint}})
  write(join(mirror,'.dsh-remote-meta.json'),{host,username,port,remotePath:directory})
  writeFileSync(join(mirror,'sample.txt'),'LOCAL_MIRROR_DO_NOT_READ')
  const config = join(dir,'remote.json')
  write(config,{remote:{qa:{host,port,username,directory,mirror}}})
  return { env:{FRIGATE_DSH_RESOURCES:config}, marker, ops, file,
    environment:{kind:'remote',ref:'test',workspace_ref:'qa',cwd:realpathSync(mirror),directory,root:directory,access:'read'} }
}
