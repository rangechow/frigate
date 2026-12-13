// Use only against a disposable, loopback instance of Frigate and the test-v2.mjs
// launcher. This test creates settings, drafts, sessions, agents, a team and a Work.
const assert = require("node:assert/strict");
const { chromium } = require(process.env.PLAYWRIGHT || "playwright");

const {
  BASE_URL, CHROME, FRIGATE_ADMIN_PASSWORD, FRIGATE_PASSWORD, TEST_ROOT,
  TEST_MODEL_ID = "deepseek-chat", SKIP_SETUP, CHECK_MODEL, SETTINGS_ONLY, SMOKE_SHOTS,
} = process.env;
assert(BASE_URL && FRIGATE_ADMIN_PASSWORD, "Set BASE_URL and FRIGATE_ADMIN_PASSWORD");
const base = new URL(BASE_URL);
assert(["localhost", "127.0.0.1", "[::1]"].includes(base.hostname), "Use a disposable local test instance");
const suffix = Date.now().toString(36);
const ref = type => type + "-" + suffix;
const name = type => "Smoke " + ref(type);
const credentials = FRIGATE_PASSWORD ? {username:"tester", password:FRIGATE_PASSWORD} : undefined;

async function smoke(page) {
  const errors = [];
  page.setDefaultTimeout(15000);
  page.on("pageerror", error => errors.push(error.message));
  page.on("response", response => {
    if (response.status() >= 400 && response.url().includes("/api/")) {
      errors.push(response.status() + " " + new URL(response.url()).pathname);
    }
  });
  page.on("dialog", async dialog => {
    if(dialog.message().includes("模型费用") && CHECK_MODEL!=="1")return dialog.dismiss();
    return dialog.accept();
  });
  const button = (label,root=page) => root.getByRole("button",{name:label,exact:true});
  const link = (label,root=page.locator(".sidebar nav")) => root.getByRole("link",{name:label,exact:true});
  const tab = label => link(label,page.locator(".settings-tabs")).click();
  const field = (label,root=page) => root.locator("label.field").filter({has:page.getByText(label,{exact:true})}).locator("input,textarea,select");
  const modal = page.getByRole("dialog");
  const fill = (label,value) => field(label,modal).fill(value);
  const start = async (label,kind) => {
    await button(label).click();
    await fill("名称",name(kind));
    await fill("引用标识",ref(kind));
  };
  const finish = async label => {
    await button(label,modal).click();
    await modal.waitFor({state:"hidden"});
  };
  const row = kind => page.locator(".setting-entry").filter({hasText:name(kind)});
  const checkWidth = async () => {
    assert(await page.evaluate(()=>document.documentElement.scrollWidth<=window.innerWidth+1), "Horizontal overflow");
  };
  const snapshot = async id => {
    if(SMOKE_SHOTS)await page.screenshot({path:SMOKE_SHOTS+"/"+id+".png",fullPage:true});
  };

  await page.goto(base.origin+"/#/settings");
  const me=await (await page.request.get(base.origin+"/api/me")).json();
  const runtimeTab=me.codex_enabled?"运行时":"DSH Runtime";
  const harness=page.getByLabel("LLM Harness",{exact:true});
  const checkCodex=async (label,root)=>{
    if(!me.codex_enabled)return;
    const engine=harness;
    assert.equal(await engine.inputValue(),"dsh");
    await engine.selectOption("codex");
    await button(label,root).click();
    await root.getByText("codex 1.0.0",{exact:true}).waitFor();
    await engine.selectOption("dsh");
    await root.getByText("验证通过",{exact:true}).waitFor();
    assert.equal(await root.getByText("codex 1.0.0",{exact:true}).count(),0);
  };
  if(me.mode==="setup"){
    await page.locator('input[name="proof"]').fill(FRIGATE_ADMIN_PASSWORD);
    await button("验证并继续").click();
    await page.locator('input[name="name"]').fill("本机验收");
    await page.locator('input[name="username"]').fill("fixture");
    const password=require("node:crypto").randomUUID();
    await page.locator('input[name="new_password"]').fill(password);
    await page.locator('input[name="confirm"]').fill(password);
    await page.locator(".people-option input").check();
    await button("创建并开启").click();
    await tab(runtimeTab);
  }else{
    await button("登录").click();
    await modal.locator('input[name="username"]').fill(process.env.FRIGATE_TEST_USERNAME || "fixture");
    await modal.locator('input[name="password"]').fill(process.env.FRIGATE_TEST_PASSWORD || FRIGATE_ADMIN_PASSWORD);
    await button("登录",modal).click();
  }
  await button("检查运行环境").waitFor();
  await checkWidth();
  assert((await page.locator(".runtime-check").innerText()).includes("协议 v2"),"Expected test-v2 launcher");
  if(SKIP_SETUP!=="1"){
    await tab("凭据");
    await start("添加凭据","credential");
    const managed=await field("凭据来源",modal).locator('option[value="managed"]').count();
    if(managed){
      await field("凭据来源",modal).selectOption("managed");
      await button("保存凭据",modal).click();
      await fill("新密钥",ref("nonsecret"));
      await button("提交新密钥",modal).click();
      await finish("完成");
      await button("轮换",row("credential")).click();
      await fill("新密钥",ref("rotated"));
      await button("提交新密钥",modal).click();
      await finish("完成");
      assert(!(await page.locator("body").innerText()).includes(ref("rotated")));
    }else{
      await finish("保存凭据");
    }
    await row("credential").getByText("已配置",{exact:true}).waitFor();
    await tab("模型");
    await start("添加提供方","provider");
    await field("模型凭据",modal).selectOption(ref("credential"));
    await finish("保存提供方");
    await start("添加模型","model");
    assert.equal(await field("适用 Harness",modal).inputValue(),"dsh");
    assert.equal(await field("认证方式",modal).count(),0);
    await field("提供方",modal).selectOption(ref("provider"));
    await fill("模型 ID",TEST_MODEL_ID);
    await finish("保存模型");
    await tab("执行环境");
    await start("添加环境","environment");
    if(TEST_ROOT)await fill("允许的根目录",TEST_ROOT);
    await field("可用范围",modal).selectOption("all");
    await finish("保存执行环境");
    await tab(runtimeTab);
    await field("默认模型").selectOption(ref("model"));
    await field("默认环境").selectOption(ref("environment"));
    await button("保存默认值").click();
    await page.getByText("已保存",{exact:true}).waitFor();
    if(me.codex_enabled){
      await harness.selectOption("codex");
      if(me.mode==="setup"||me.mode==="managed"){
        await field("认证方式").selectOption("chatgpt");
        await button("保存 Codex 认证").click();
        await page.getByText(/订阅所属管理员 ·/).waitFor();
        await button("登录 ChatGPT").waitFor();
      }
      await field("认证方式").selectOption("api_key");
      await field("Codex 提供方").selectOption(ref("provider"));
      await button("保存 Codex 认证").click();
      await page.getByText("已保存 Codex 认证",{exact:true}).waitFor();
      assert.equal(await page.locator(".codex-account").count(),0);
      await tab("模型");
      await start("添加模型","codex");
      assert.equal(await field("适用 Harness",modal).inputValue(),"codex");
      assert.equal(await field("提供方",modal).count(),0);
      assert.equal(await field("认证方式",modal).count(),0);
      await fill("模型 ID","codex-test");
      const posting=page.waitForRequest(r=>r.method()==="POST"&&r.url().endsWith("/api/settings/models"));
      await finish("保存模型");
      const body=(await posting).postDataJSON();
      assert(body.engine==="codex"&&!("auth_mode" in body)&&!("provider_ref" in body));
      await row("codex").waitFor();
      await tab(runtimeTab);
      assert.equal(await field("Codex 提供方").inputValue(),ref("provider"));
      await harness.selectOption("dsh");
      assert.equal(await field("默认模型").locator('option[value="'+ref("codex")+'"]').count(),0);
      console.log("Passed centralized Codex subscription and team key settings, separate harness models");
    }
  }
  await button("检查运行环境").click();
  await page.locator(".runtime-check").getByText("验证通过",{exact:true}).waitFor();
  await checkCodex("检查运行环境",page.locator(".runtime-check"));
  await page.getByLabel("指标协议").selectOption("v2");
  await page.locator(".runtime-counters").waitFor();
  await snapshot("runtime");
  const environment=await field("默认环境").inputValue();
  const model=await field("默认模型").inputValue();
  await tab("执行环境");
  if(SKIP_SETUP!=="1"){
    await button("检查绑定",row("environment")).click();
    await row("environment").getByText("验证通过",{exact:true}).waitFor();
    await checkCodex("检查绑定",row("environment"));
  }
  await page.setViewportSize({width:390,height:844});
  await checkWidth();
  await tab("模型");
  if(CHECK_MODEL==="1"&&SKIP_SETUP!=="1"){
    await button("测试连接",row("model")).click();
    await row("model").getByText("验证通过",{exact:true}).waitFor();
    if(me.codex_enabled){
      await harness.selectOption("codex");
      await button("测试连接",row("codex")).click();
      await row("codex").getByText("codex 1.0.0",{exact:true}).waitFor();
      assert.equal(await row("model").count(),0);
      await start("添加模型","failure");
      await fill("模型 ID","codex-failure");
      await finish("保存模型");
      await button("测试连接",row("failure")).click();
      await row("failure").getByText("codex_turn_failed",{exact:true}).waitFor();
      assert.match(await row("failure").innerText(),/Responses API/);
      assert.doesNotMatch(await row("failure").innerText(),/private-fixture-error/);
      await harness.selectOption("dsh");
      await row("model").getByText("验证通过",{exact:true}).waitFor();
    }
  }
  await checkWidth();
  await snapshot("mobile");
  await page.setViewportSize({width:1440,height:900});
  if(SETTINGS_ONLY!=="1"){
    async function createAgent(kind,debug){
      await link("Agents").click();
      await button("新建 Agent").click();
      await field("名称").fill(name(kind));
      await field("Prompt · Markdown").fill("Frigate test fixture.");
      const engine=field("LLM Harness");
      const codex=me.codex_enabled&&debug;
      assert.equal(await engine.inputValue(),"dsh");
      if(codex){
        await field("运行配置（Profile）").selectOption("frigate");
        await engine.selectOption("codex");
        assert.equal(await field("运行配置（Profile）").count(),0);
        await engine.selectOption("dsh");
        assert.equal(await field("运行配置（Profile）").inputValue(),"frigate");
        await engine.selectOption("codex");
      }
      if(model){
        const target=codex&&SKIP_SETUP!=="1"?ref("codex"):model;
        const options=field("模型").locator("option:not([value=''])");
        await options.first().waitFor({state:"attached"});
        if(me.codex_enabled&&SKIP_SETUP!=="1"){
          const other=codex?model:ref("codex");
          assert(!(await options.evaluateAll((items,ref)=>items.some(item=>JSON.parse(item.value)[0]===ref),other)));
        }
        const value=await options.evaluateAll((items,ref)=>items.find(item=>
          item.value===ref||item.value.startsWith("[")&&JSON.parse(item.value)[0]===ref)?.value,target);
        assert(value,"Configured model missing");
        await field("模型").selectOption(value);
      }
      if(environment)await field("执行环境").selectOption(environment);
      if(debug){
        const hasMemory=await field("记忆来源").locator("option").evaluateAll(items=>items.some(item=>item.value.includes("test-memory")));
        if(hasMemory){
          const section=page.locator(".capabilities details").filter({hasText:"长期记忆"});
          await section.locator("summary").click();
          const options=field("记忆来源").locator("option");
          await field("记忆来源").selectOption(await options.evaluateAll(items=>items.find(item=>item.value.includes("test-memory")).value));
          await page.getByLabel("允许正式工作写入记忆").check();
          const mcp=page.locator(".capabilities details").filter({hasText:"MCP 服务"});
          await mcp.locator("summary").click();
          await button("添加绑定",mcp).click();
          const services=field("资源引用",mcp);
          await services.selectOption(await services.locator("option").evaluateAll(items=>items.find(item=>item.value.includes("test-mcp")).value));
          await mcp.getByLabel("仅允许指定工具").check();
          await mcp.getByLabel("query").check();
        }
        await button("保存草稿").click();
        await button("新建会话").click();
        const send = async value => {
          await field("测试消息").fill(value);
          await button("发送").click();
        };
        const complete = i=>page.locator(".test-log").getByText("正常结束",{exact:true}).nth(i).waitFor();
        await send("hello");
        await complete(0);
        await send("approve");
        await button("仅允许本次").waitFor();
        await snapshot("approval");
        await page.reload();
        assert.equal(await engine.inputValue(),codex?"codex":"dsh");
        await page.locator(".debug-panel").getByText(codex?"Codex":"DSH",{exact:true}).waitFor();
        if(hasMemory){
          assert(await page.getByLabel("允许正式工作写入记忆").isChecked());
          assert(await page.getByLabel("query").isChecked());
          assert(!await page.getByLabel("inspect").isChecked());
          console.log("Passed managed memory write and scoped MCP tool selection after reload");
        }
        await button("仅允许本次").click();
        await complete(1);
        await send("question");
        const interaction=page.locator(".interaction");
        await interaction.waitFor();
        const choices=interaction.locator("input");
        if(await choices.count())await choices.first().check();
        else await interaction.locator("textarea").first().fill("Fixture answer");
        await button("发送回答").click();
        await complete(2);
        await page.locator(".test-log .run-toggle").last().click();
        await page.locator(".run-evidence").getByText(/恢复会话/).waitFor();
        await send("hold");
        const latest=page.locator(".test-log .run-row").last();
        await latest.getByText("执行中",{exact:true}).waitFor();
        await button("停止",latest).click();
        await latest.getByText("已停止",{exact:true}).waitFor();
        await send("error");
        await latest.getByText("失败",{exact:true}).waitFor();
        await button("重试",latest).click();
        await button("确认重试",latest).click();
        await page.locator(".test-log .run-row").nth(5).getByText("失败",{exact:true}).waitFor();
        await send("lost");
        await latest.getByText("状态待确认",{exact:true}).waitFor();
        assert.equal(await button("重试",latest).count(),0);
        await button("记录已核实的终态",latest).click();
        await field("实际终态",latest).selectOption("failed");
        await field("核实依据",latest).fill("Disposable test executor ended without result.");
        await button("保存终态",latest).click();
        await latest.getByText("失败",{exact:true}).waitFor();
      }
      await button("发布更新").click();
      await button("确认发布").click();
      await page.getByRole("heading",{name:name(kind),exact:true}).waitFor();
      await button("查看配置").click();
      await page.locator(".inspected-capabilities").getByText(codex?"Codex":"DSH",{exact:true}).waitFor();
    }
    await createAgent("leader",true);
    await createAgent("member",false);
    if(me.codex_enabled)console.log("Passed per-engine checks, Codex draft, debug, publication and default DSH member");
    await link("Teams").click();
    await button("新建 Team").click();
    await field("名称").fill(name("team"));
    await field("队长").selectOption({label:name("leader")+" · v1"});
    await page.getByLabel("选择成员").selectOption({label:name("member")});
    await button("添加").click();
    await button("保存 Team").click();
    await button("Webhook").waitFor();
    const teamPage=page.url();
    await button("Webhook").click();
    await page.getByLabel("启用接收").check();
    await page.getByLabel("启用独立密钥验证").check();
    await field("关键词").fill("ERROR\n连接超时");
    await page.getByLabel("启用触发冷却").check();
    await page.getByLabel("有未结束的 Webhook Work 时忽略新消息").check();
    await field("工作要求").fill("分析故障原因");
    await field("标题").fill(name("webhook"));
    const sample="service=orders\nERROR 连接超时";
    await field("样例正文").fill(sample);
    await button("测试过滤").click();
    await page.getByText("通过过滤",{exact:true}).waitFor();
    await checkWidth();
    await snapshot("webhook");
    await page.setViewportSize({width:390,height:844});
    await checkWidth();
    await snapshot("webhook-mobile");
    await page.setViewportSize({width:1440,height:900});
    await button("保存配置").click();
    const secret=await modal.getByLabel("密钥",{exact:true}).inputValue();
    await button("我已保存密钥").click();
    await button("显示地址").click();
    const url=new URL(await page.getByLabel("地址",{exact:true}).inputValue());
    assert.equal(url.origin,base.origin);
    assert(url.pathname.startsWith("/hooks/"));
    await button("隐藏地址").click();
    const post=async body=>{
      const result=await fetch(url,{method:"POST",headers:{Authorization:"Bearer "+secret},body});
      assert(result.ok,"unexpected webhook status "+result.status);
      return result.json();
    };
    assert.equal((await post("INFO")).status,"filtered");
    const receipt=await post(sample);
    assert.equal(receipt.status,"accepted");
    assert.equal((await post("ERROR 2")).reason,"cooldown");
    await button("投递记录").click();
    await page.getByLabel("回执编号").fill(receipt.receipt_id);
    await button("查询").click();
    await page.locator(".hook-history article").getByText("已创建",{exact:true}).waitFor();
    await page.locator(".hook-history article button").click();
    await page.locator("summary").filter({hasText:"原始输入"}).click();
    assert.equal(await page.locator("details[open] .transcript pre").textContent(),sample);
    await button("确认完成").click();
    await page.waitForFunction(()=>document.querySelector(".properties .status-picker select")?.value==="done");
    console.log("Passed Webhook configuration, preview, credentials, filtering, cooldown, receipt and Work");
    await page.goto(teamPage);
    await button("派发工作").click();
    await field("标题").fill(name("work"));
    if(environment)await field("执行环境").selectOption(environment);
    await button("预览并确认").click();
    await page.locator(".member-scopes summary").waitFor();
    if(me.codex_enabled){
      const scopes=await page.locator(".preview .target-scope").allTextContents();
      assert(scopes.some(t=>t.includes("Codex"))&&scopes.some(t=>t.includes("DSH")),"Expected mixed engine assignments");
    }
    await button("保存并派发").click();
    await button("确认完成").click();
    await page.waitForFunction(()=>document.querySelector(".properties .status-picker select")?.value==="done");
  }
  await link("Settings").click();
  if(SETTINGS_ONLY!=="1"){
    await page.getByLabel("指标协议").selectOption("v2");
    await page.locator(".runtime-metrics").getByText(/已保留 [1-9]/).waitFor();
  }
  await page.locator(".account-trigger").click();
  await button("退出登录",modal).click();
  await button("登录").waitFor();
  await checkWidth();
  assert.deepEqual(errors,[]);
  console.log("Passed Settings and authentication"+(SETTINGS_ONLY==="1"?"":", Agent, debug, approvals, questions, session resume, cancellation, retry, manual resolution, Work and Team"));
}

(async()=>{
  const browser=await chromium.launch({executablePath:CHROME||undefined,headless:true});
  try{
    const page=await browser.newPage({httpCredentials:credentials,viewport:{width:1440,height:900}});
    try{await smoke(page);}catch(e){
      console.error("Failed on",new URL(page.url()).hash,await page.getByRole("alert").allTextContents());
      throw e;
    }
  }finally{await browser.close();}
})().catch(err=>{console.error(err.message);process.exitCode=1;});
