"use client";
import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity, ArrowRight, Bot, CheckCircle2, Circle, Cpu, Database, HardDrive, KeyRound,
  LockKeyhole, LogIn, Pencil, Plus, RefreshCw, Save, Server, ServerCog, UsersRound, Trash2,
} from "lucide-react";
import { Banner, Badge, Empty, Field, Header, Section, Spin, useSave } from "./components";
import { api, canUseChatGPT, date, type Engine, engineName, type Operator, refreshIdentity, useData, useOperator, usePage } from "./data";
import { CodexAccount } from "./codex-account";
import { EngineSelect } from "./resources";
import { People } from "./people";
import {
  type Catalog, type Check, type Credential, type EditTarget, type Environment, type Model, type Provider, type RuntimeSettings,
  checkFor, checkNames, checking, entityPath, purposes, sourceNames,
} from "./settings-data";
import { SettingsEditor } from "./settings-editor";
import { RuntimeMetrics, SessionCleanup, UnconfirmedRuns } from "./recovery";

export const settingsTabs=(operator?:Operator)=>[
  {key:"runtime",label:operator?.protocol===2&&operator.codex_enabled?"运行时":"DSH Runtime",icon:ServerCog},
  {key:"models",label:"模型",icon:Cpu},
  {key:"environments",label:"执行环境",icon:Server},
  {key:"credentials",label:"凭据",icon:KeyRound},
  {key:"people",label:"人员与权限",icon:UsersRound},
] as const;

function Login({operator}:{operator:Operator}){
  const [pending,setPending]=useState(false);
  const [error,setError]=useState("");
  return <section className="panel login-panel">
    <span className="settings-symbol"><LockKeyhole size={21}/></span>
    <h2>管理员设置</h2>
    <p className="muted">当前身份仅可使用已授权的资源。管理运行时、模型、执行环境和凭据需要管理员权限。</p>
    {operator.login_enabled?<form onSubmit={async e=>{
      e.preventDefault();
      const input=e.currentTarget.elements.namedItem("password") as HTMLInputElement;
      const password=input.value;
      input.value="";
      setPending(true);setError("");
      try{await api("/auth/login","POST",{password});refreshIdentity();}
      catch(e){setError((e as Error).message);setPending(false);}
    }}>
      <Field label="管理员密码"><input name="password" type="password" autoComplete="current-password" required/></Field>
      <Banner text={error}/>
      <button className="primary" disabled={pending}><LogIn size={15}/>登录管理界面</button>
    </form>:<p className="notice">请联系部署管理员开通管理身份或配置受信任的登录入口。</p>}
    <a href="#/agents">返回 Agents <ArrowRight size={14}/></a>
  </section>;
}

export function Settings({page}:{page?:string}){
  const me=useOperator();
  const [selected,setSelected]=useState<Engine>("dsh");
  const [signedIn,setSignedIn]=useState(false);
  if(me.isPending)return <Spin/>;
  if(me.isError)return <Banner text={me.error.message}/>;
  const operator=me.data;
  const legacy=operator.mode==="legacy";
  const tabs=settingsTabs(operator).filter(t=>{
    if(t.key==="people")return legacy||operator.can_manage;
    if(t.key==="credentials")return operator.can_manage;
    return operator.can_manage||!legacy||t.key==="runtime";
  });
  const tab=tabs.find(t=>t.key===page)??tabs[0];
  const codex=operator.protocol===2&&!!operator.codex_enabled;
  const engine=codex?selected:"dsh";
  const showEngine=codex&&["runtime","models","environments"].includes(tab.key);
  const showAccount=canUseChatGPT(operator)&&engine==="codex"&&(tab.key==="runtime"||tab.key==="models");
  return <div className="settings-view">
    <Header title="Settings" description={operator.can_manage?"工作空间的运行配置与人员权限":"浏览工作空间的运行环境与可用资源"}/>
    <nav className="settings-tabs" aria-label="设置分类">
      {tabs.map(({key,label,icon:Icon})=><a key={key} href={"#/settings/"+key} aria-current={tab.key===key?"page":undefined}>
        <Icon size={16}/>{label}
      </a>)}
    </nav>
    {showEngine&&<div className="toolbar">
      <label className="inline">检查引擎 <EngineSelect label="检查引擎" value={engine} change={setSelected} enabled/></label>
      <small>{canUseChatGPT(operator)&&engine==="dsh"&&tab.key!=="environments"?"选择 Codex 可登录 ChatGPT 并查看个人额度。":"切换后显示该引擎的检查结果。"}Agent 的执行引擎在草稿中设置。</small>
    </div>}
    {showAccount&&<CodexAccount key={operator.id} onSignedIn={setSignedIn}/>}
    {tab.key==="people"?<People operator={operator}/>:
      operator.can_manage?<SettingsContent key={tab.key} page={tab.key} engine={engine} signedIn={showAccount&&signedIn}/>:
      !legacy?<SettingsSummary page={tab.key} engine={engine}/>:
      operator.can_resolve?<UnconfirmedRuns/>:<Login operator={operator}/>}
  </div>;
}

// Summary data has a separate projection. Never request credentials, secret
// sources, management-only resource metadata or health checks for a viewer.
function SettingsSummary({page,engine}:{page:string;engine:Engine}){
  const summary=useData<Omit<Catalog,"credentials">>("/settings/summary");
  if(summary.isError)return <Banner text={summary.error.message}/>;
  if(!summary.data)return <Spin/>;
  const {runtime,models=[],providers=[],environments=[]}=summary.data;
  const last=checkFor(runtime,engine);
  const entries=(title:string,rows:(Environment|Provider|Model)[],defaultRef?:string)=><Section title={title} count={rows.length}>
    {!rows.length&&<Empty title={"暂无"+title}/>}
    {rows.map(item=><div key={item.ref} className="setting-entry">
      <div className="entry-heading"><strong>{item.name}</strong>{item.ref===defaultRef&&<Badge tone="artifact-kind">默认</Badge>}</div>
      <div className="muted">
        {"kind" in item && [item.kind==="remote"?"远程":"本地",item.access==="read"?"只读":"读写",item.capacity&&("并发 "+item.capacity),item.scope==="admin"&&"仅管理员"].filter(Boolean).join(" · ")}
        {"model_id" in item && [providers.find(p=>p.ref===item.provider_ref)?.name,item.model_id].filter(Boolean).join(" · ")}
      </div>
      <div className="row-line">
        <Badge tone={item.enabled?"published":"archived"}>{item.enabled?"已启用":"已停用"}</Badge>
        {checkFor(item,engine)?.status&&<small>{checkNames[checkFor(item,engine)!.status]}</small>}
      </div>
    </div>)}
  </Section>;
  if(page==="models")return <div className="stack">{entries("模型提供方",providers)}{entries("模型",models,runtime.default_model_ref)}</div>;
  if(page==="environments")return entries("执行环境",environments,runtime.default_environment_ref);
  return <Section title="运行时概览" action={<Badge>只读</Badge>}>
    <div className="property"><span>启动器协议</span>v{runtime.protocol}</div>
    <div className="property"><span>运行时检查</span>{last?.status?checkNames[last.status]:"未检查"}</div>
    {runtime.concurrency>0&&<div className="property"><span>并发上限</span>{runtime.concurrency}</div>}
    {runtime.timeout_seconds>0&&<div className="property"><span>执行时限</span>{runtime.timeout_seconds} 秒</div>}
    <div className="property"><span>可用模型</span><a href="#/settings/models">{models.filter(m=>m.enabled).length} 个</a></div>
    <div className="property"><span>执行环境</span><a href="#/settings/environments">{environments.filter(e=>e.enabled).length} 个</a></div>
    {!!last?.capabilities?.length&&<div className="tags">{last.capabilities.map(k=><Badge key={k}>{k}</Badge>)}</div>}
  </Section>;
}
type PageProps={catalog:Catalog;edit:(target:EditTarget)=>void};
type EngineProps={engine:Engine;signedIn:boolean};
function SettingsContent({page,engine,signedIn}:{page:string}&EngineProps){
  const runtime=useData<RuntimeSettings>("/settings/runtime");
  const models=usePage<Model>("/settings/models");
  const providers=usePage<Provider>("/settings/providers");
  const environments=usePage<Environment>("/settings/environments");
  const credentials=usePage<Credential>("/settings/credentials");
  const [target,edit]=useState<EditTarget>();
  const [feedback,setFeedback]=useState("");
  const openEditor=(target:EditTarget)=>{setFeedback("");edit(target);};
  const error=[runtime,models,providers,environments,credentials].find(q=>q.isError)?.error?.message;
  if(error)return <Banner text={error}/>;
  if(!runtime.data||!models.data||!providers.data||!environments.data||!credentials.data)return <Spin/>;
  const catalog={runtime:runtime.data,models:models.data,providers:providers.data,environments:environments.data,credentials:credentials.data};
  return <>
    {feedback&&<div role="status" className="notice">{feedback}</div>}
    {page==="runtime"?<RuntimePage catalog={catalog} engine={engine} signedIn={signedIn}/>:
      page==="models"?<ModelsPage catalog={catalog} engine={engine} signedIn={signedIn} edit={openEditor}/>:
      page==="environments"?<EnvironmentsPage catalog={catalog} engine={engine} edit={openEditor}/>:
      <CredentialsPage catalog={catalog} edit={openEditor}/>}
    {target&&<SettingsEditor key={target.kind} target={target} catalog={catalog} close={()=>edit(undefined)}
      saved={name=>setFeedback("已保存 "+name)} rotate={item=>edit({kind:"rotate",item})}/>}
  </>;
}

function CheckControl({path,label,last,engine,confirmation,disabled}:{path:string;label:string;last?:Check;engine:Engine;confirmation?:string;disabled?:boolean}){
  const {save,error,pending}=useSave();
  const client=useQueryClient();
  const [requested,setRequested]=useState("");
  const id=requested||(checking(last)?last?.id:undefined);
  const result=useQuery({queryKey:["settings-check",id],enabled:!!id,retry:false,
    queryFn:async()=>{
      const next=await api<Check>("/settings/checks/"+encodeURIComponent(id!));
      if(!checking(next))void client.invalidateQueries({queryKey:["workspace","default"]});
      return next;
    },
    refetchInterval:query=>checking(query.state.data)?1000:false,
  });
  const check=(last?.id===id&&!checking(last))?last:result.data??last;
  const tone=!check?"unpublished":check.status==="passed"?"published":check.status==="failed"?"failed":check.status==="stale"?"unknown":"running";
  return <div className="check-control">
    <div className="row-line">
      <Badge tone={tone}>{check?checkNames[check.status]:"未检查"}</Badge>
      {check?.checked_at&&<small>{date(check.checked_at)}</small>}
      <button type="button" onClick={async()=>{
        if(confirmation&&!window.confirm(confirmation))return;
        const r=await save<{check_id:string}>(path+"/check","POST",engine==="codex"?{engine}:undefined);
        if(r)setRequested(r.check_id);
      }} disabled={pending||checking(check)||disabled}><RefreshCw size={13}/>{label}</button>
    </div>
    {check?.message&&check.message!=="检查通过"&&<p className={check.status==="failed"?"danger":"muted"}>{check.message}</p>}
    {check?.code&&<small>{check.code}</small>}
    {!!check?.versions&&<div className="tags">{Object.entries(check.versions).map(([name,v])=><Badge key={name}>{name} {v}</Badge>)}</div>}
    {!!check?.capabilities?.length&&<div className="tags">{check.capabilities.map(cap=><Badge key={cap} tone="artifact-kind">{cap}</Badge>)}</div>}
    <Banner text={error||result.error?.message}/>
  </div>;
}

const codexCredential=(c:Credential)=>c.source!=="dsh"&&!!c.endpoint&&!/^https:\/\/api\.deepseek\.com\/*$/i.test(c.endpoint);

function RuntimePage({catalog,engine,signedIn}:{catalog:Catalog}&EngineProps){
  const operator=useOperator().data;
  const r=catalog.runtime;
  const last=checkFor(r,engine);
  const {models,environments,credentials,providers}=catalog;
  const {save,pending,error}=useSave();
  const [saved,setSaved]=useState(false);
  const [draft,setDraft]=useState<RuntimeSettings>();
  const v=draft??r;
  const change=(patch:Partial<RuntimeSettings>)=>{setDraft({...v,...patch});setSaved(false);};
  const stale=draft&&draft.revision!==r.revision;
  const readyCredentials=credentials.filter(c=>c.purpose==="model"&&c.configured&&c.enabled&&(engine!=="codex"||codexCredential(c)));
  const personal=engine==="codex"&&canUseChatGPT(operator);
  const modelReady=models.some(m=>m.enabled&&checkFor(m,engine)?.status==="passed");
  const environmentReady=environments.some(e=>e.enabled&&checkFor(e,engine)?.status==="passed");
  const steps=[
    {label:"检查运行时",detail:last?checkNames[last.status]:"确认版本和可用插件",link:"#runtime-check",done:last?.status==="passed"},
    {label:"配置模型凭据",detail:signedIn?"已登录个人 ChatGPT":readyCredentials.length?readyCredentials.length+" 份凭据可用":personal?"登录 ChatGPT 或关联 API Key":"关联已有授权或设置新密钥",link:personal?"#/settings/models":"#/settings/credentials",done:signedIn||!!readyCredentials.length},
    {label:"设置模型",detail:modelReady?"连接测试通过":models.some(m=>m.enabled&&(personal||m.auth_mode!=="chatgpt"))?"已登记模型，请测试连接":personal||providers.some(p=>p.enabled)?"添加受支持的模型":"先登记提供方，再添加模型",link:"#/settings/models",done:modelReady},
    {label:"绑定工作区",detail:environmentReady?"工作区绑定已核对":environments.some(e=>e.enabled)?"已登记环境，请检查绑定":"可选择本地或远端目录",link:"#/settings/environments",done:environmentReady},
  ];
  return <div className="split settings-runtime">
    <div className="stack">
      <Section title="运行时检查" className="runtime-check">
        <div className="row-line"><span className="settings-symbol"><Activity size={19}/></span>
          <div className="grow"><b>{engine==="codex"?"Codex":"DSH · "+(r.profile_ref||"默认 Profile")}</b><p className="muted">启动器协议 v{r.protocol} · 配置 r{r.revision}</p></div>
        </div>
        <CheckControl key={engine} engine={engine} path="/settings/runtime" label="检查运行环境" last={last}/>
        <p className="muted">只读取版本和能力，不会请求模型或在远端执行任务。</p>
        {r.protocol===2&&!operator?.codex_enabled&&<p className="muted">Codex 尚未启用。请在部署环境中设置 FRIGATE_CODEX_BIN 后重启服务。</p>}
      </Section>
      <Section title="执行默认值">
        <form onSubmit={async e=>{
          e.preventDefault();
          const body={expected_revision:v.revision,profile_ref:v.profile_ref,default_model_ref:v.default_model_ref,
            default_environment_ref:v.default_environment_ref,concurrency:v.concurrency,timeout_seconds:v.timeout_seconds};
          if(await save("/settings/runtime","PUT",body)){setDraft(undefined);setSaved(true);}
        }}>
          <Field label={r.protocol===2?"DSH 运行配置（Profile）":"运行配置（Profile）"}><select value={v.profile_ref} onChange={e=>change({profile_ref:e.target.value})}>
            {[...new Set([r.profile_ref,...r.profiles??[]])].map(name=><option key={name} value={name}>{name||"部署默认配置"}</option>)}
          </select></Field>
          <div className="two">
            <Field label="默认模型"><select value={v.default_model_ref||""} onChange={e=>change({default_model_ref:e.target.value})}>
              <option value="">未指定</option>
              {models.filter(m=>m.auth_mode!=="chatgpt").map(m=><option key={m.ref} value={m.ref} disabled={!m.enabled}>{m.name}{!m.enabled&&" · 已停用"}</option>)}
            </select></Field>
            <Field label="默认环境"><select value={v.default_environment_ref||""} onChange={e=>change({default_environment_ref:e.target.value})}>
              <option value="">未指定</option>
              {environments.map(env=><option key={env.ref} value={env.ref} disabled={!env.enabled}>{env.name}{!env.enabled&&" · 已停用"}</option>)}
            </select></Field>
          </div>
          <div className="two">
            <Field label="全局并发上限"><input type="number" min={1} max={r.max_concurrency} required value={v.concurrency||""} onChange={e=>change({concurrency:Number(e.target.value)})}/><small>部署上限 {r.max_concurrency}</small></Field>
            <Field label="默认超时（秒）"><input type="number" min={1} max={r.max_timeout_seconds} required value={v.timeout_seconds||""} onChange={e=>change({timeout_seconds:Number(e.target.value)})}/><small>部署上限 {r.max_timeout_seconds} 秒</small></Field>
          </div>
          <p className="muted">新绑定使用这些默认值。已派发工作保留原模型和目标。</p>
          <Banner text={error||(stale?"配置已更新，请重新读取后编辑。":undefined)}/>
          <div className="actions">
            <button className="primary" disabled={pending||!draft||!!stale}><Save size={15}/>保存默认值</button>
            {draft&&<button type="button" onClick={()=>setDraft(undefined)}>重新读取</button>}
            {saved&&<span role="status" className="status-success">已保存</span>}
          </div>
        </form>
      </Section>
      <UnconfirmedRuns/>
      <SessionCleanup/>
    </div>
    <aside className="stack">
      <Section title="开始使用" className="setup-guide">
        {steps.map(({label,detail,link,done},i)=><a key={label} href={link} onClick={e=>{
          if(!i){e.preventDefault();document.querySelector<HTMLButtonElement>(".runtime-check button")?.focus();}
        }}>
          {done?<CheckCircle2 className="status-success" size={17}/>:<Circle size={17}/>}
          <div className="grow"><strong>{label}</strong><small>{detail}</small></div><ArrowRight size={14}/>
        </a>)}
        <a href="#/agents/new"><Bot size={17}/><strong className="grow">创建并测试 Agent</strong><ArrowRight size={14}/></a>
      </Section>
      <Section title="资源概览" className="resource-totals">
        <div className="property"><span>提供方</span>{providers.length} 个</div>
        <div className="property"><span>启用模型</span>{models.filter(m=>m.enabled).length} 个</div>
        <div className="property"><span>执行环境</span>{environments.filter(e=>e.enabled).length} 个</div>
        <div className="property"><span>凭据写入</span>{r.managed_credentials?"已开放":"仅外部引用"}</div>
      </Section>
      <RuntimeMetrics/>
    </aside>
  </div>;
}
function Name({item,isDefault}:{item:{name:string;ref:string;enabled:boolean;revision:number};isDefault?:boolean}){
  return <div className="entry-heading">
    <strong>{item.name}</strong>
    {isDefault&&<Badge tone="artifact-kind">默认</Badge>}
    {!item.enabled&&<Badge tone="archived">已停用</Badge>}
    <small>{item.ref} · r{item.revision}</small>
  </div>;
}
function ModelsPage({catalog,edit,engine,signedIn}:PageProps&EngineProps){
  const {runtime,models,providers,credentials}=catalog;
  const codex=engine==="codex";
  const personal=canUseChatGPT(useOperator().data);
  const compatible=(item:Model)=>{
    const provider=providers.find(p=>p.ref===item.provider_ref);
    return credentials.some(c=>c.ref===provider?.credential_ref&&codexCredential(c));
  };
  const test=(item:Model)=>{
    const subscription=item.auth_mode==="chatgpt";
    if(subscription&&!codex)return <small>请切换到 Codex 检查引擎。</small>;
    if(subscription&&!signedIn)return <small>登录个人 ChatGPT 账号后可测试连接。</small>;
    if(codex&&!subscription&&!compatible(item))return <small>此服务地址或凭据来源不支持 Codex。</small>;
    return <CheckControl key={engine} engine={engine} path={entityPath("models",item.ref)} last={checkFor(item,engine)} label="测试连接" disabled={!item.enabled}
      confirmation={"将使用 "+engineName(engine)+" 向 "+item.name+" 发送固定短消息。"+(subscription?"这会消耗个人订阅额度。":"不会使用工具，但可能产生模型费用。")+"继续测试？"}/>;
  };
  return <div className="stack">
    <Section title="模型提供方" count={providers.length} action={<button onClick={()=>edit({kind:"providers"})}><Plus size={15}/>添加提供方</button>}>
      {codex&&<p className="muted">通过 API Key 使用 Codex 时，请配置支持 Responses API 的服务地址，使用部署环境或 Frigate 管理的密钥。{personal&&"个人 ChatGPT 订阅可直接添加模型。"}</p>}
      {!providers.length&&<Empty title="尚未添加提供方" detail="使用 API Key 时，请先绑定模型凭据，再将提供方关联到授权地址。"/>}
      {!credentials.some(c=>c.configured&&c.enabled&&c.purpose==="model")&&<a href="#/settings/credentials" className="inline-link"><KeyRound size={15}/>前往配置凭据</a>}
      {providers.map(item=><div className="setting-entry" key={item.ref}>
        <div><Name item={item}/><p className="muted">{item.endpoint}</p></div>
        <div><small>凭据</small><p>{credentials.find(c=>c.ref===item.credential_ref)?.name||item.credential_ref}</p></div>
        <button onClick={()=>edit({kind:"providers",item})}><Pencil size={13}/>编辑</button>
      </div>)}
    </Section>
    <Section title="模型" count={models.length} action={<button onClick={()=>edit({kind:"models"})} disabled={!personal&&!providers.some(p=>p.enabled)}><Plus size={15}/>添加模型</button>}>
      {!models.length&&<Empty title="尚未登记模型" detail={personal?"可通过 ChatGPT Login 添加个人订阅模型，或选择提供方使用 API Key。":"添加提供方后，可登记模型和受支持的推理参数。"}/>}
      {models.map(item=><div className="setting-entry" key={item.ref}>
        <div><Name item={item} isDefault={item.ref===runtime.default_model_ref}/>
          <p>{item.auth_mode==="chatgpt"?"ChatGPT Login · 仅本人":providers.find(p=>p.ref===item.provider_ref)?.name??item.provider_ref} · {item.model_id}</p>
          {item.options_schema?.reasoning_effort?.enum&&<small>推理强度 {item.options_schema.reasoning_effort.enum.join(" / ")}</small>}
        </div>
        {test(item)}
        <button onClick={()=>edit({kind:"models",item})}><Pencil size={13}/>编辑</button>
      </div>)}
    </Section>
  </div>;
}
function EnvironmentsPage({catalog,edit,engine}:PageProps&{engine:Engine}){
  return <Section title="执行环境" count={catalog.environments.length} action={<button onClick={()=>edit({kind:"environments"})}><Plus size={15}/>添加环境</button>}>
    <p className="muted">每个环境关联一个受管工作区。检查结果只代表最近一次绑定核对。</p>
    {!catalog.environments.length&&<Empty title="暂无执行环境" detail="从本地目录开始，或关联已有 dsh-remote 工作区。"/>}
    {catalog.environments.map(item=>{
      const Icon=item.kind==="remote"?Server:HardDrive;
      return <div key={item.ref} className="setting-entry">
        <div>
          <Name item={item} isDefault={catalog.runtime.default_environment_ref===item.ref}/>
          <p className="inline"><Icon size={14}/>{item.kind==="remote"?item.workspace_ref:"本地"} · {item.default_directory||item.root}</p>
          <small>{item.access==="read"?"只读":"读写"} · 并发 {item.capacity} · {item.scope==="admin"?"仅管理员":"工作空间成员"}</small>
        </div>
        <CheckControl key={engine} engine={engine} path={entityPath("environments",item.ref)} last={checkFor(item,engine)} label="检查绑定" disabled={!item.enabled}/>
        <button onClick={()=>edit({kind:"environments",item})}><Pencil size={13}/>编辑</button>
      </div>;
    })}
  </Section>;
}
function CredentialsPage({catalog,edit}:PageProps){
  const {credentials,runtime}=catalog;
  const {save,error,pending}=useSave();
  const canAdd=runtime.managed_credentials||!!runtime.credential_sources?.length;
  return <Section title="凭据" count={credentials.length} action={<button disabled={!canAdd} onClick={()=>edit({kind:"credentials"})}><Plus size={15}/>添加凭据</button>}>
    <p className="muted">仅展示凭据来源和引用关系。外部凭据由部署管理员在原来源更新。</p>
    <Banner text={error}/>
    {!canAdd&&<div className="notice">部署尚未开放受管写入或可关联的外部凭据。请联系部署管理员。</div>}
    {!credentials.length&&<Empty title="暂无凭据" detail="添加模型凭据后，可在模型页配置提供方。"/>}
    {credentials.map(item=>{
      const users=catalog.providers.filter(p=>p.credential_ref===item.ref);
      const path=entityPath("credentials",item.ref);
      return <div key={item.ref} className="setting-entry">
        <div>
          <Name item={item}/>
          <p className="inline"><Database size={14}/>{sourceNames[item.source]}{item.source_ref&&" · "+item.source_ref}</p>
          <small>{purposes[item.purpose]}{item.endpoint&&" · "+item.endpoint}</small>
        </div>
        <div>
          <Badge tone={item.configured?"published":"unknown"}>{item.configured?"已配置":"未配置"}</Badge>
          <p>引用 {item.reference_count} 项{users.length?" · "+users.map(p=>p.name).join("、"):""}</p>
          {item.rotated_at&&<small>最近轮换 {date(item.rotated_at)}</small>}
        </div>
        <div className="actions">
          {item.writable&&item.enabled&&<button onClick={()=>edit({kind:"rotate",item})}><KeyRound size={13}/>{item.pending_operation?"核对写入":item.configured?"轮换":"设置密钥"}</button>}
          {item.enabled&&<button className="danger" disabled={pending} onClick={()=>{
            if(window.confirm("停用 "+item.name+"？依赖它的任务将无法继续派发。请另行核对正在运行的任务。"))
              void save(path+"/disable","POST",{expected_revision:item.revision});
          }}>停用</button>}
          <button className="danger" disabled={pending||item.reference_count>0} title={item.reference_count?"请先解除所有引用":"删除凭据"}
            onClick={()=>{
              if(window.confirm(item.source==="managed"?"永久删除受管凭据 "+item.name+"？":"解除 "+item.name+" 的绑定？外部值会保留。"))
                void save(path,"DELETE",{expected_revision:item.revision});
            }}><Trash2 size={13}/>{item.source==="managed"?"删除":"解除绑定"}</button>
        </div>
      </div>;
    })}
  </Section>;
}
