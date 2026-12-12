// Browser smoke test against a private, memory-only Frigate using the v1 fixture.
// Requires built web/out and bin/frigate. PLAYWRIGHT and CHROME match web-smoke.cjs.
const assert = require("node:assert/strict");
const {spawn} = require("node:child_process");
const {once} = require("node:events");
const {createServer} = require("node:net");
const {resolve} = require("node:path");
const {setTimeout: sleep} = require("node:timers/promises");
const {chromium} = require(process.env.PLAYWRIGHT || "playwright");

async function smoke(page, base) {
  const errors = [];
  page.setDefaultTimeout(12000);
  page.on("pageerror", e => errors.push(e.message));
  page.on("response", res => {
    if (res.status() >= 400 && res.url().includes("/api/")) errors.push(res.status()+" "+new URL(res.url()).pathname);
  });
  page.on("dialog", dialog => dialog.accept());
  async function api(path, body) {
    const res = await fetch(base+"/api/"+path, {
      method:body?"POST":"GET", headers:{"Content-Type":"application/json"}, body:JSON.stringify(body),
    });
    assert(res.ok, path+" HTTP "+res.status);
    return res.json();
  }
  const open = hash => page.goto(base+"/#/"+hash);
  const button = name => page.getByRole("button",{name,exact:true});
  const click = name => button(name).click();
  const field = label => page.locator("label.field").filter({has:page.getByText(label,{exact:true})}).locator("input,textarea,select");
  const inspect = async () => {
    await click("预览并确认");
    await page.locator(".schedule-proof time").first().waitFor();
  };
  const saved = async name => {
    await click("保存并启用");
    await page.getByRole("heading",{name,exact:true}).waitFor();
    const id = new URL(page.url()).hash.split("/").at(-1);
    return (await api("work-schedules/"+id)).schedule;
  };
  const widths = async () => {
    for (const width of [390,1440]) {
      await page.setViewportSize({width,height:900});
      assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1), "Horizontal overflow at "+width);
    }
  };
  const agent = await api("agents",{spec:{identity:{name:"测试员"}, instructions:"Schedule fixture"}});
  await api("agents/"+agent.id+"/publish",{expected_draft_revision:1});
  const future = new Date(Date.now()+3*86400000).toISOString().slice(0,10);
  const create = async (kind,name,quick=false) => {
    await open("works/new");
    await click(kind);
    if (quick) await field("何时创建 Work").selectOption("now");
    await field("时区").fill("Asia/Shanghai");
    if (kind==="指定时间") await field("派发时间").fill(future+"T09:00");
    else await field("开始日期（可选）").fill(future);
    await field("计划名称").fill(name);
    await field("标题").fill(kind==="指定时间"?name+" 工作":"日报 {{scheduled_date}}");
    await field("要求").fill("运行本地测试");
    await field("负责人").selectOption("agent:"+agent.id);
    await inspect();
  };

  await create("指定时间","预约复查");
  await widths();
  const single = await saved("预约复查");
  assert.equal(single.next_fire_at, future+"T01:00:00Z");
  assert.equal((await api("works")).items.length,0);
  await click("暂停");
  await click("恢复");
  await click("确认恢复");
  await button("暂停").waitFor();
  assert.equal((await api("work-schedules/"+single.id)).schedule.state,"active");

  await create("周期重复","工作日报");
  assert.equal(await page.locator(".schedule-proof time").count(),5);
  const recurring = await saved("工作日报");
  await click("立即派发一次");
  await click("确认额外派发");
  await page.locator(".run-row").getByText("正常结束",{exact:true}).waitFor();
  const generated = (await api("works?source=scheduled")).items;
  assert.equal(generated.length,1);
  assert.equal(generated[0].schedule.schedule_id,recurring.id);
  assert.equal(generated[0].schedule.mode,"manual");
  assert(!generated[0].title.includes("{{"));
  assert.equal((await api("work-schedules/"+recurring.id)).schedule.next_fire_at,recurring.next_fire_at);

  await click("定时跟进本 Work");
  await click("周期跟进");
  await field("计划名称").fill("报价跟进");
  await field("结束日期（必填）").fill(new Date(Date.now()+30*86400000).toISOString().slice(0,10));
  await field("到点请负责人做什么").fill("检查最新报价。");
  await inspect();
  const follow = await saved("报价跟进");
  assert.equal(follow.work_id,generated[0].id);
  assert.equal((await api("works?source=scheduled&has_follow_up=true")).items.length,1);
  await click("变更记录");
  await page.locator(".schedule-history").first().waitFor();

  await create("指定时间","提前建单",true);
  await click("创建 Work 并预约");
  await page.getByRole("heading",{name:"提前建单 工作",exact:true}).waitFor();
  const queued = (await api("works?source=manual&has_follow_up=true")).items;
  assert.equal(queued.length,1);
  assert.equal((await api("works/"+queued[0].id+"/runs")).items.length,0);
  await click("停止相关执行");
  await click("预览停止范围");
  await page.locator(".schedule-impact").getByText("提前建单",{exact:true}).waitFor();
  await click("仅停止");
  await button("预览停止范围").waitFor({state:"hidden"});
  assert.equal((await api("work-schedules/"+queued[0].follow_up.id)).schedule.state,"paused");
  await open("works");
  await click("定时任务");
  await page.locator("button.schedule-row").first().waitFor();
  await widths();
  await click("停用全局派发");
  await click("恢复全局派发");
  await button("停用全局派发").waitFor();
  assert.deepEqual(errors,[]);
  console.log("PASS schedule UI: single and recurring dispatch, run-now, follow-up, delayed first run, scope stop, global pause and mobile layout");
}

(async()=>{
  const socket=createServer();
  socket.listen(0,"127.0.0.1");
  await once(socket,"listening");
  const addr="127.0.0.1:"+socket.address().port;
  socket.close();
  await once(socket,"close");
  const base="http://"+addr;
  const server=spawn(resolve(process.env.FRIGATE_BIN||"bin/frigate"),[],{
    stdio:"inherit",env:{PATH:process.env.PATH,FRIGATE_ADDR:addr,FRIGATE_MEMORY:"1",
      FRIGATE_DSH_LAUNCHER:process.execPath,FRIGATE_DSH_ARGS:JSON.stringify([resolve("scripts/test-executor.mjs")])},
  });
  let browser,page;
  try{
    for(let i=0;i<100;i++){
      if((await fetch(base+"/healthz").catch(()=>null))?.ok)break;
      assert(server.exitCode===null&&i<99,"Private Frigate did not start");
      await sleep(100);
    }
    browser=await chromium.launch({headless:true,executablePath:process.env.CHROME||undefined});
    page=await browser.newPage({viewport:{width:1440,height:900},timezoneId:"UTC"});
    await smoke(page,base);
  }catch(e){
    if(page)console.error("Failed on",page.url(),await page.getByRole("alert").allTextContents());
    throw e;
  }finally{
    if(browser)await browser.close();
    if(server.exitCode===null&&server.signalCode===null){
      server.kill("SIGTERM");
      await once(server,"exit");
    }
  }
})().catch(err=>{console.error(err);process.exitCode=1;});
