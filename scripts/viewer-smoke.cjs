// Exercise the access switch in two independent browsers against a disposable
// memory store. Run from the repository root with a built binary and web/out.
const assert = require("node:assert/strict");
const {spawn} = require("node:child_process");
const {randomUUID} = require("node:crypto");
const {once} = require("node:events");
const {mkdtemp, readFile, readdir, rm} = require("node:fs/promises");
const {createServer} = require("node:net");
const {tmpdir} = require("node:os");
const {join, resolve} = require("node:path");
const {setTimeout: sleep} = require("node:timers/promises");
const {chromium} = require(process.env.PLAYWRIGHT || "playwright");

const button = (root,name) => root.getByRole("button",{name,exact:true});
const roleInput = root => root.getByRole("combobox",{name:"角色",exact:true});
const input = (root,name) => root.locator('input[name="'+name+'"]');
const dialog = page => page.getByRole("dialog");
async function newPassword(page,password) {
  await input(page,"new_password").fill(password);
  await input(page,"confirm").fill(password);
}
async function checkWidth(page) {
  for(const width of [390,1440]){
    await page.setViewportSize({width,height:900});
    assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),
      "Unexpected horizontal overflow at "+width+" px on "+new URL(page.url()).hash);
  }
}
async function login(page,username,password,personal) {
  const form=dialog(page);
  await button(page,"登录").click();
  await input(form,"username").fill(username);
  await input(form,"password").fill(password);
  await button(form,"登录").click();
  if(personal){
    await newPassword(form,personal);
    await button(form,"设置密码并登录").click();
  }
  await form.waitFor({state:"hidden"});
  await page.locator(".account-trigger span").waitFor();
}

async function capture(page,name){
  if(!process.env.SMOKE_SHOTS)return;
  await page.evaluate(async()=>{
    await document.fonts.ready;
    window.scrollTo({top:0,behavior:"instant"});
    await new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)));
  });
  await page.screenshot({path:join(process.env.SMOKE_SHOTS,name+".png"),animations:"disabled"});
}
async function smoke(admin,visitor,base,code){
  const errors=[];
  for(const page of [admin,visitor]){
    page.setDefaultTimeout(12000);
    page.on("pageerror",e=>errors.push(e.message));
    page.on("response",res=>{
      if(res.status()>=400&&res.url().includes("/api/"))errors.push(res.status()+" "+new URL(res.url()).pathname);
    });
  }
  const goto = (page,path) => page.goto(base+"/#/"+path);
  async function seed(path,data){
    const res=await admin.request.post(base+"/api/"+path,{data,headers:{"Idempotency-Key":randomUUID()}});
    assert(res.ok(),path+" failed with "+res.status());
    return res.json();
  }
  const adminPassword=randomUUID(),personal=randomUUID();
  const a=dialog(admin);
  await goto(admin,"settings/people");
  await button(admin,"开启权限管理").waitFor();
  const exampleDirectory="/private/fixture/frigate-demo";
  const agent=await seed("agents",{spec:{identity:{name:"测试员"},instructions:"初始版本的测试指令",
    skills:[{ref:"qa"}],execution:{directory:exampleDirectory}}});
  const agentPath="agents/"+agent.id;
  await seed(agentPath+"/publish",{expected_draft_revision:1});
  const team=await seed("teams",{name:"体验组",leader_agent_id:agent.id});
  const plan={name:"每周检查",action:"create_work",state:"paused",
    rule:{kind:"cron",timezone:"Asia/Shanghai",expression:"0 9 * * 1"},
    template:{title:"查看者可读模板",description:"汇总结果",assignee_type:"agent",assignee_id:agent.id,priority:"high"}};
  const preview=await seed("work-schedules/preview-trigger",plan);
  const schedule=(await seed("work-schedules",{...plan,preview_revision:preview.preview_revision})).schedule;
  const work=(await seed("works",{title:"权限演示",assignee_type:"agent",assignee_id:agent.id,suppress_run:true})).entity;
  const workPath="works/"+work.id;
  await goto(visitor,agentPath+"/edit");
  await button(visitor,"开始测试").waitFor();
  assert(await button(visitor,"发布更新").isEnabled());
  assert.equal(await visitor.getByLabel("工作目录",{exact:true}).inputValue(),exampleDirectory);
  await button(admin,"开启权限管理").click();
  await input(a,"proof").fill(code);
  await button(a,"验证并继续").click();
  await input(a,"name").fill("管理员甲");
  await input(a,"username").fill("user_a");
  await newPassword(a,adminPassword);
  await a.getByRole("checkbox").check();
  await button(a,"创建并开启").click();
  await button(admin,"添加人员").waitFor();
  await visitor.getByText("只读模式",{exact:true}).waitFor();
  await button(visitor,"复制 Prompt").waitFor();
  assert(await button(visitor,"发布更新").isDisabled());
  assert(await button(visitor,"开始测试").isDisabled());
  const draft=await (await visitor.request.get(base+"/api/"+agentPath+"/draft")).json();
  assert.equal(draft.spec.instructions,"初始版本的测试指令");
  assert(!JSON.stringify(draft).includes(exampleDirectory));
  await checkWidth(admin);
  console.log("PASS first administrator setup and immediate revocation in a second browser");

  const views=[];
  const audit=req=>{
    const path=new URL(req.url()).pathname;
    if(path.startsWith("/api/")&&(req.method()!=="GET"||/\/debug-sessions|\/settings\/credentials|\/people/.test(path)))views.push(path);
  };
  visitor.on("request",audit);
  await goto(admin,workPath);
  await goto(visitor,workPath);
  await button(visitor,"编辑 Work").waitFor();
  assert(await button(visitor,"编辑 Work").isDisabled());
  assert.equal(await visitor.locator(".composer").count(),0);
  await seed(workPath+"/comments",{content:"演示备注",comment_type:"note"});
  await visitor.locator(".comment").getByText("管理员甲",{exact:true}).waitFor();
  await button(admin,"启动当前负责人").click();
  await button(admin,"确认派发").click();
  await visitor.locator(".run-row").getByText("正常结束",{exact:true}).first().waitFor();
  await visitor.locator(".run-toggle").first().click();
  await visitor.getByText("Frigate integration fixture",{exact:true}).first().waitFor();
  await visitor.getByRole("link",{name:/查看本次配置/}).first().click();
  const prompt=visitor.locator("textarea.prompt");
  assert.equal(await prompt.inputValue(),"初始版本的测试指令");
  assert(!await prompt.isEditable());
  await visitor.locator("summary").filter({hasText:"Skills"}).click();
  await visitor.getByText("qa",{exact:true}).waitFor();
  await capture(visitor,"viewer");
  await checkWidth(visitor);
  await goto(visitor,"teams/"+team.id+"/webhook");
  await visitor.getByRole("heading",{name:"过滤与触发"}).waitFor();
  assert.equal(await button(visitor,"复制地址").count(),0);
  const hook=await (await visitor.request.get(base+"/api/teams/"+team.id+"/webhook")).json();
  assert(hook.config&&!hook.path&&!hook.secret);
  await button(visitor,"投递记录").click();
  await visitor.getByLabel("回执编号").waitFor();
  await goto(visitor,"works/schedules/"+schedule.id);
  await visitor.getByText(plan.template.title,{exact:true}).waitFor();
  assert.equal(await button(visitor,"编辑计划").count(),0);
  await button(visitor,"变更记录").click();
  await visitor.getByText("查看当时的配置",{exact:true}).click();
  await visitor.locator(".schedule-history").getByText(plan.template.title,{exact:true}).waitFor();
  await goto(visitor,"settings");
  await visitor.locator(".settings-view .panel").first().waitFor();
  await goto(visitor,"works");
  await visitor.getByLabel("搜索 Work",{exact:true}).fill("权限演示");
  await visitor.locator(".work-table-row").first().waitFor();
  visitor.off("request",audit);
  assert.deepEqual(views,[]);
  assert.equal((await visitor.request.post(base+"/api/works",{data:{title:"不可写"}})).status(),401);
  console.log("PASS anonymous Work updates, logs, exact Agent version, read-only webhook, schedules and public Settings");

  await goto(admin,"settings/people");
  await button(admin,"添加人员").click();
  await input(a,"username").fill("user_b");
  await input(a,"name").fill("开发者乙");
  await roleInput(a).selectOption("developer");
  await button(a,"添加人员").click();
  const temp=await a.getByLabel("临时密码",{exact:true}).inputValue();
  await button(a,"完成").click();
  await login(visitor,"user_b",temp,personal);
  assert.equal(await visitor.getByLabel("搜索 Work",{exact:true}).inputValue(),"权限演示");
  assert(await button(visitor,"新建 Work").isEnabled());
  await goto(visitor,"works/schedules");
  await button(visitor,"新建定时任务").waitFor();
  assert.equal(await button(visitor,"停用全局派发").count(),0);
  await goto(visitor,"works/schedules/"+schedule.id);
  await button(visitor,"编辑计划").waitFor();
  await goto(visitor,"teams/"+team.id+"/webhook");
  await button(visitor,"复制地址").waitFor();
  await goto(visitor,agentPath+"/edit");
  await prompt.fill("开发者乙提交的新指令");
  await button(visitor,"发布更新").click();
  await button(visitor,"确认发布").click();
  await visitor.getByRole("heading",{name:"测试员",exact:true}).waitFor();
  await goto(visitor,agentPath+"/v1");
  await visitor.getByRole("combobox",{name:"对比版本",exact:true}).selectOption("v2");
  await visitor.getByText("Prompt · 有变化",{exact:true}).click();
  await visitor.getByText("开发者乙提交的新指令",{exact:true}).waitFor();
  await checkWidth(visitor);
  console.log("PASS developer activation, filter preservation, shared Agent publication and version comparison");

  await goto(visitor,workPath);
  await visitor.locator(".composer").waitFor();
  await visitor.locator(".comment").getByText("管理员甲",{exact:true}).waitFor();
  assert.equal(await button(visitor.locator(".comment"),"编辑").count(),0);
  await visitor.locator(".composer textarea").fill("协作备注");
  await visitor.locator(".composer").getByRole("checkbox").check();
  await button(visitor,"预览评论触发").click();
  await button(visitor,"发送评论").click();
  await button(visitor.locator(".comment").filter({hasText:"协作备注"}),"编辑").waitFor();
  await admin.locator("tr").filter({hasText:"开发者乙"}).getByText("正常",{exact:true}).waitFor();
  await capture(admin,"people");
  await button(admin,"查看 开发者乙 详情").click();
  await button(a,"修改姓名与角色").click();
  await roleInput(a).selectOption("viewer");
  await button(a,"保存修改").click();
  await a.waitFor({state:"hidden"});
  await button(visitor,"登录").waitFor();
  await button(visitor,"编辑 Work").waitFor();
  assert(await button(visitor,"编辑 Work").isDisabled());
  assert.equal(new URL(visitor.url()).hash,"#/"+workPath);
  await login(visitor,"user_b",personal);
  await button(visitor,"编辑 Work").waitFor();
  assert(await button(visitor,"编辑 Work").isDisabled());
  assert.equal((await visitor.request.post(base+"/api/works",{data:{title:"不可写"}})).status(),403);
  await button(admin,"操作记录").click();
  await admin.locator(".people-table tbody").getByText(/开发者.*→.*查看者/).first().waitFor();
  await capture(admin,"people-audit");
  await checkWidth(admin);
  console.log("PASS role change, session revocation, signed-in viewer and administrator audit");

  await admin.locator(".people-toolbar button").filter({hasText:"人员"}).first().click();
  const accountRow=admin.locator("tr").filter({hasText:"开发者乙"});
  const manage=async action=>{
    await button(admin,"查看 开发者乙 详情").click();
    await button(a,action).click();
    await button(a,"确认"+action).click();
  };
  await manage("强制退出");
  await button(visitor,"登录").waitFor();
  await login(visitor,"user_b",personal);
  await manage("停用账号");
  await accountRow.getByText("已停用",{exact:true}).waitFor();
  await button(visitor,"登录").waitFor();
  const loginURL=base+"/api/auth/login";
  assert.equal((await visitor.request.post(loginURL,{data:{username:"user_b",password:personal}})).status(),401);
  await manage("恢复账号");
  const restored=await a.getByLabel("临时密码",{exact:true}).inputValue();
  assert(restored&&restored!==temp);
  await button(a,"完成").click();
  await accountRow.getByText("待激活",{exact:true}).waitFor();
  await login(visitor,"user_b",restored,randomUUID());
  await accountRow.getByText("正常",{exact:true}).waitFor();
  assert(await button(visitor,"编辑 Work").isDisabled());
  console.log("PASS force logout, disable, restore, reactivation and retained permissions");

  await button(admin,"关闭权限管理").click();
  await input(a,"proof").fill(adminPassword);
  await a.getByRole("checkbox").check();
  await button(a,"确认关闭").click();
  await button(admin,"重新开启权限管理").waitFor();
  await visitor.getByRole("link",{name:"开放模式"}).waitFor();
  assert.equal(await button(admin,"添加人员").count(),0);
  await button(admin,"重新开启权限管理").click();
  await input(a,"username").fill("user_a");
  await input(a,"password").fill(adminPassword);
  await a.getByRole("checkbox").check();
  await button(a,"确认开启").click();
  await admin.locator("tr").filter({hasText:"开发者乙"}).getByText("查看者",{exact:true}).waitFor();
  await button(visitor,"登录").waitFor();
  assert.deepEqual(errors,[]);
  console.log("PASS reopening with existing admin, preserved people and role assignments");
}

(async()=>{
  const socket=createServer();
  socket.listen(0,"127.0.0.1");
  await once(socket,"listening");
  const addr="127.0.0.1:"+socket.address().port;
  socket.close();
  await once(socket,"close");
  const base="http://"+addr;
  const dir=await mkdtemp(join(tmpdir(),"frigate-viewer-"));
  const server=spawn(resolve(process.env.FRIGATE_BIN||"bin/frigate"),[],{
    stdio:"inherit",env:{PATH:process.env.PATH,FRIGATE_ADDR:addr,FRIGATE_MEMORY:"1",TMPDIR:dir,
      FRIGATE_WEB_ROOT:resolve(process.env.FRIGATE_WEB_ROOT||"web/out"),
      FRIGATE_DSH_LAUNCHER:process.execPath,FRIGATE_DSH_ARGS:JSON.stringify([resolve("scripts/test-executor.mjs")])},
  });
  let browser,admin,visitor;
  try{
    for(let i=0;i<100;i++){
      if((await fetch(base+"/healthz").catch(()=>null))?.ok)break;
      assert(server.exitCode===null&&server.signalCode===null&&i<99,"Private Frigate did not start");
      await sleep(100);
    }
    const codeFile=(await readdir(dir)).find(f=>f.startsWith("frigate-setup-"));
    assert(codeFile,"Missing local initialization code");
    const code=(await readFile(join(dir,codeFile),"utf8")).trim();
    browser=await chromium.launch({headless:true,executablePath:process.env.CHROME||undefined});
    admin=await browser.newPage({viewport:{width:1440,height:900}});
    visitor=await browser.newPage({viewport:{width:1440,height:900}});
    await smoke(admin,visitor,base,code);
  }catch(e){
    for(const page of [admin,visitor])if(page)console.error("Failed on",page.url(),await page.getByRole("alert").allTextContents());
    throw e;
  }finally{
    await browser?.close();
    if(server.exitCode===null&&server.signalCode===null){
      server.kill("SIGTERM");
      await once(server,"exit");
    }
    await rm(dir,{recursive:true,force:true});
  }
})().catch(err=>{console.error(err);process.exitCode=1;});
