"use client";

import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Check, ChevronLeft, ChevronRight, Copy, Eye, EyeOff, History, RefreshCw, RotateCw, Settings2, Webhook } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Back, Badge, Banner, Empty, Field, Go, Header, Section, Spin, useSave } from "./components";
import { api, Page, priorities, query, states, Team, useAccess, useFilterState, WebhookInput, WebhookTemplate, Work } from "./data";

type Config = WebhookTemplate & {
  revision:number; enabled:boolean; require_secret:boolean; keywords:string[]; ignore_case:boolean;
  cooldown_seconds:number; block_unfinished:boolean;
};
type Delivery = {
  receipt_id:string; created_at:string; bytes:number; status:string; reason?:string; work_id?:string; identifier?:string;
};
type Overview = {
  codex_subscription_required?:boolean;codex_subscription_owner?:boolean;codex_subscription_ready?:boolean;
  updated_by?:string;
  can_manage:boolean; config?:Config; path?:string; cooldown_until?:string; pending:number;
  blockers:Pick<Work,"id"|"identifier"|"title"|"archived"|"status">[];
  stats:Record<string,number>; records:Page<Delivery>;
};
type Preview = {matched:boolean; keywords:string[]};
type Saved = {config:Config; path:string; secret?:string};

const outcome:Record<string,string> = {
  filtered:"未命中", cooldown:"冷却中", unfinished_work:"工作未结束", overloaded:"队列已满",
  unavailable:"保存失败", pending:"等待创建", created:"已创建", failed:"创建失败",
};
const time = (s:string)=>new Date(s).toLocaleString("zh-CN",{hour12:false});
const count = (n:number)=>n.toLocaleString("zh-CN");

function Template({value}:{value:WebhookTemplate}){
  return <div className="hook-template">
    <strong>{value.title||"未填写标题"}</strong> <Badge>{priorities[value.priority]}</Badge>
    <p className="pre">{value.description||"未填写工作要求"}</p>
    {value.acceptance_criteria&&<><b>验收标准</b><p className="pre">{value.acceptance_criteria}</p></>}
  </div>;
}

export function WebhookSource({input,teamName}:{input:WebhookInput;teamName:string}){
  return <Section title="Webhook 投递" action={<a className="inline-link" href={`#/teams/${input.team_id}/webhook`}>{teamName}<ChevronRight size={14}/></a>}>
    <div className="hook-source">
      <span>接收时间</span><time dateTime={input.received_at}>{time(input.received_at)}</time>
      <span>回执编号</span><code>{input.receipt_id}</code>
      <span>命中词</span><span>{input.keywords?.join("、")||"未设置过滤条件"}</span>
    </div>
    <details><summary>原始输入 <small>{input.encoding}</small></summary>
      <div className="transcript"><pre>{input.body}</pre></div>
    </details>
    <details><summary>投递时的 Work 模板</summary><Template value={input}/></details>
  </Section>;
}

function Credential({value,secret=false}:{value:string;secret?:boolean}){
  const [shown,setShown]=useState(secret);
  const [message,setMessage]=useState("");
  const label=secret?"密钥":"地址";
  const masked=secret?"••••••••••••":value.split("/hooks/")[0]+"/hooks/••••••••";
  async function copy(){
    try{
      await navigator.clipboard.writeText(value);
      setMessage(label+"已复制");
    }catch{
      setShown(true);
      setMessage("浏览器未允许自动复制，请点击输入框全选并手动复制。");
    }
  }
  return <>
    <div className="hook-credential">
      <input readOnly value={shown?value:masked} aria-label={label} onClick={e=>e.currentTarget.select()}/>
      <button type="button" aria-label={(shown?"隐藏":"显示")+label} aria-pressed={shown} onClick={()=>setShown(!shown)}>{shown?<EyeOff size={15}/>:<Eye size={15}/>}</button>
      <button type="button" onClick={()=>void copy()}><Copy size={14}/>复制{label}</button>
    </div>
    {message&&<small role="status">{message}</small>}
  </>;
}

function SecretDialog({value,close}:{value:string;close:()=>void}){
  const dialog=useRef<HTMLDialogElement>(null);
  useEffect(()=>{
    const el=dialog.current!;
    el.showModal();
    return ()=>el.close();
  },[]);
  return <dialog className="settings-editor" ref={dialog} onCancel={close} aria-labelledby="secret-heading">
    <div className="modal-heading"><h2 id="secret-heading">独立密钥已生成</h2></div>
    <div className="hook-secret">
      <p>密钥仅展示一次。请妥善保存，并在每次 POST 时携带以下请求头。</p>
      <code>Authorization: Bearer &lt;密钥&gt;</code>
      <Credential value={value} secret/>
      <div className="actions"><button type="button" className="primary" onClick={close}><Check size={15}/>我已保存密钥</button></div>
    </div>
  </dialog>;
}

function OverviewPanel({data,refresh,busy,go}:{data:Overview;refresh:()=>void;busy:boolean;go:Go}){
  const {stats:s,config,blockers,pending,cooldown_until:until}=data;
  const accepted=(s.pending||0)+(s.created||0)+(s.failed||0);
  const rejected=(s.overloaded||0)+(s.unavailable||0);
  const total=accepted+rejected+(s.filtered||0)+(s.cooldown||0)+(s.unfinished_work||0);
  const activeCooldown=until&&Date.parse(until)>Date.now();
  return <Section title="接收概览" action={<button type="button" onClick={refresh} disabled={busy}><RefreshCw size={14}/>刷新</button>}>
    <dl className="runtime-counters hook-counts">
      <div><dt>已校验</dt><dd>{count(total)}</dd></div>
      <div><dt>已受理</dt><dd>{count(accepted)}</dd></div>
      <div><dt>已创建</dt><dd>{count(s.created||0)}</dd></div>
    </dl>
    <dl className="hook-stats">
      {["filtered","cooldown","unfinished_work","pending","failed","overloaded","unavailable"].map(key=>
        <div key={key}><dt>{key==="cooldown"?"冷却丢弃":key==="unfinished_work"?"未结束拦截":outcome[key]}</dt><dd>{count(s[key]||0)}</dd></div>)}
    </dl>
    <small>按当前保留的投递记录统计</small>
    {data.updated_by&&<div className="property"><span>最后修改人</span><span>{data.updated_by}</span></div>}
    {activeCooldown&&<p className="notice">冷却至 {time(until)}</p>}
    {(config?.block_unfinished||!config)&&!!(pending||blockers?.length)&&<div className="hook-blockers">
      <h3>未结束的 Webhook 工作</h3>
      {pending>0&&<p className="muted">{count(pending)} 条已受理消息等待创建 Work</p>}
      {blockers?.map(w=><button type="button" className="work-link" key={w.id} onClick={()=>go(`works/${w.id}`)}>
        <small>{w.identifier}</small><span className="grow">{w.title}{w.archived&&"（已归档）"}</span><Badge tone={w.status}>{states[w.status]}</Badge>
      </button>)}
    </div>}
  </Section>;
}

function WebhookRules({config:c,needsGrant}:{config:Config;needsGrant:boolean}){
  return <div className="stack">
    <Section title="过滤与触发">
      <div className="property"><span>接收状态</span><span>{needsGrant?"等待授权":c.enabled?"已启用":"已停用"}</span></div>
      <div className="property"><span>独立密钥</span><span>{c.require_secret?"需要验证":"未启用"}</span></div>
      <div className="property"><span>关键词</span><span className="pre">{c.keywords?.join("\n")||"不过滤"}</span></div>
      {!!c.keywords?.length&&<div className="property"><span>匹配方式</span><span>{c.ignore_case?"忽略大小写":"区分大小写"}</span></div>}
      <div className="property"><span>触发冷却</span><span>{c.cooldown_seconds?c.cooldown_seconds+" 秒":"未启用"}</span></div>
      <div className="property"><span>未结束拦截</span><span>{c.block_unfinished?"有未结束的 Webhook 工作时忽略新消息":"未启用"}</span></div>
    </Section>
    <Section title="Work 模板"><Template value={c}/></Section>
  </div>;
}

function WebhookEditor({config,path,endpoint,overview,subscription,needsGrant}:{
  config:Config;path:string;endpoint:string;overview:React.ReactNode;subscription:boolean;needsGrant:boolean;
}){
  const [draft,setDraft]=useState<Config>();
  const current=draft??config;
  const [sample,setSample]=useState("");
  const [preview,setPreview]=useState<{config:Config;result:Preview}>();
  const result=preview?.config===current?preview.result:undefined;
  const [testing,setTesting]=useState(false);
  const [previewError,setPreviewError]=useState("");
  const [secret,setSecret]=useState("");
  const [saved,setSaved]=useState("");
  const {save,pending,error,setError}=useSave();
  const conflict=draft&&draft.revision!==config.revision;
  const missingSecret=subscription&&current.enabled&&!current.require_secret;
  const keywords=current.keywords??[];
  const hasFilter=keywords.some(k=>k.trim());
  function change(values:Partial<Config>){
    setDraft({...current,...values});
    setSaved(""); setError(""); setPreview(undefined); setPreviewError("");
  }
  function reset(){
    setDraft(undefined); setError(""); setPreview(undefined); setPreviewError("");
  }
  async function test(){
    setTesting(true); setPreviewError(""); setPreview(undefined);
    try{ setPreview({config:current,result:await api<Preview>(endpoint+"/preview","POST",{config:current,body:sample})}); }
    catch(e){setPreviewError((e as Error).message);}
    finally{setTesting(false);}
  }
  async function commit(rotate?:"key"|"secret"){
    if(missingSecret)return;
    if(rotate&&!window.confirm(`重新生成${rotate==="key"?"接收地址":"独立密钥"}？旧${rotate==="key"?"地址":"密钥"}会立即失效。`))return;
    if(config.require_secret&&!current.require_secret&&!window.confirm("关闭独立密钥验证后，持有地址的系统即可投递。确认关闭？"))return;
    setSaved("");
    const response=await save<Saved>(endpoint,"PUT",{...current,rotate_key:rotate==="key",rotate_secret:rotate==="secret"});
    if(!response)return;
    reset();
    setSaved(rotate==="key"?"接收地址已更新":"配置已保存");
    if(response.secret)setSecret(response.secret);
  }
  return <form onSubmit={e=>{e.preventDefault();void commit();}}>
    {secret&&<SecretDialog value={secret} close={()=>setSecret("")}/>}
    <fieldset className="hook-edit" disabled={pending||testing}>
      <div className="stack">
        <Section title="接收地址" action={<label className="inline"><input type="checkbox" checked={current.enabled} onChange={e=>change({enabled:e.target.checked})}/>启用接收</label>}>
          <Credential value={location.origin+path} key={path}/>
          <div className="row-line hook-help"><small className="grow">地址含访问凭证，请勿公开。使用 POST 发送非空正文，最大 256 KiB。</small>
            <button className="subtle" type="button" disabled={!!draft||missingSecret} onClick={()=>void commit("key")}><RotateCw size={14}/>重新生成地址</button>
          </div>
          <div className="row-line">
            <label className="inline grow"><input type="checkbox" checked={current.require_secret} onChange={e=>change({require_secret:e.target.checked})}/>启用独立密钥验证</label>
            {config.require_secret&&current.require_secret&&<button className="subtle" type="button" disabled={!!draft} onClick={()=>void commit("secret")}><RotateCw size={14}/>重新生成密钥</button>}
          </div>
          {current.require_secret&&<p className="muted">{config.require_secret?"请求头需携带 Authorization: Bearer <密钥>。":"保存配置后生成密钥，仅展示一次。"}</p>}
          {missingSecret&&<p className="danger">请先开启独立密钥验证，才能用个人订阅接收 Webhook。</p>}
        </Section>
        <Section title="过滤与触发">
          <Field label="关键词"><textarea rows={3} placeholder={"ERROR\n连接超时"} value={keywords.join("\n")} onChange={e=>change({keywords:e.target.value.split("\n")})}/></Field>
          <div className="row-line hook-help">
            <small className="grow">每行一个关键词，最多 64 个，每个最多 256 字节。正文包含任意一个即命中。</small>
            <label className="inline"><input type="checkbox" checked={current.ignore_case} onChange={e=>change({ignore_case:e.target.checked})}/>忽略大小写</label>
          </div>
          {!hasFilter&&<p className="notice">未设置关键词，所有消息都会通过过滤。</p>}
          <div className="hook-rule">
            <div className="row-line">
              <label className="inline"><input type="checkbox" checked={current.cooldown_seconds!==0} onChange={e=>change({cooldown_seconds:e.target.checked?60:0})}/>启用触发冷却</label>
              {current.cooldown_seconds!==0&&<label className="inline"><input aria-label="冷却秒数" type="number" required min={1} max={86400}
                value={Number.isNaN(current.cooldown_seconds)?"":current.cooldown_seconds} onChange={e=>change({cooldown_seconds:e.target.valueAsNumber||NaN})}/>秒</label>}
            </div>
            <small>只处理首条，冷却期间的后续命中消息仅记录并丢弃，计时不延长。可设 1 至 86400 秒。</small>
          </div>
          <div className="hook-rule">
            <label className="inline"><input type="checkbox" checked={current.block_unfinished} onChange={e=>change({block_unfinished:e.target.checked})}/>有未结束的 Webhook Work 时忽略新消息</label>
            <small>包括待验收和已阻塞的工作。全部完成或取消后才可再次触发。</small>
          </div>
          {current.block_unfinished&&current.cooldown_seconds>0&&<p className="notice">冷却到期且工作结束后，下一条命中消息才会创建 Work。</p>}
        </Section>
        <Section title="Work 模板">
          <Field label="标题"><input value={current.title} required={current.enabled} placeholder="例如，订单服务故障分析" onChange={e=>change({title:e.target.value})}/></Field>
          <Field label="工作要求"><textarea rows={4} value={current.description} required={current.enabled} placeholder="队长应如何处理收到的整条消息？" onChange={e=>change({description:e.target.value})}/></Field>
          <Field label="验收标准"><textarea rows={2} value={current.acceptance_criteria} onChange={e=>change({acceptance_criteria:e.target.value})}/></Field>
          <Field label="优先级"><select value={current.priority} onChange={e=>change({priority:e.target.value})}>
            {Object.entries(priorities).map(([key,label])=><option key={key} value={key}>{label}</option>)}
          </select></Field>
        </Section>
      </div>
      <aside className="stack">
        {overview}
        <Section title="测试过滤">
          <Field label="样例正文"><textarea rows={4} value={sample} placeholder="粘贴一条消息" onChange={e=>{setSample(e.target.value);setPreview(undefined);setPreviewError("");}}/></Field>
          <div className="row-line">
            <button type="button" disabled={!sample} onClick={()=>void test()}>测试过滤</button>
            <small>仅预览，不派发或计入冷却</small>
          </div>
          <Banner text={previewError}/>
          {result&&<div className="hook-rule" role="status">
            <Badge tone={result.matched?"done":"archived"}>{result.matched?"通过过滤":"未命中"}</Badge>
            {result.matched&&<>
              {!!result.keywords?.length&&<p>命中 {result.keywords.join("、")}</p>}
              <h3>Work 预览</h3><Template value={current}/>
              <details><summary>完整输入</summary><p className="pre">{sample}</p></details>
            </>}
          </div>}
        </Section>
      </aside>
    </fieldset>
    <div className="hook-save">
      <Banner text={conflict?"另一位操作者已修改配置，请放弃本次更改后重新编辑。":error}/>
      <div className="actions">
        <span className="grow" role="status">{saved|| (draft?"有未保存的更改":"")}</span>
        {draft&&<button type="button" onClick={reset} disabled={pending||testing}>放弃更改</button>}
        <button className="primary" disabled={(!draft&&!needsGrant)||missingSecret||conflict||pending||testing}>{pending?"保存中…":"保存配置"}</button>
      </div>
    </div>
  </form>;
}

function DeliveryHistory({endpoint,go}:{endpoint:string;go:Go}){
  const [text,setText]=useState("");
  const [receipt,setReceipt]=useState("");
  const [pages,setPages]=useState<string[]>([]);
  const searchParams=query({receipt_id:receipt,cursor:pages.at(-1)});
  const path=searchParams?endpoint+"?"+searchParams:endpoint;
  const records=useQuery({
    queryKey:["workspace","default",path],queryFn:()=>api<Overview>(path),select:data=>data.records,
    gcTime:0,retry:false,placeholderData:keepPreviousData,
  });
  const next=records.data?.next_cursor;
  function search(id:string){
    setPages([]); setReceipt(id.trim());
  }
  return <Section title="投递记录" action={<button disabled={records.isFetching} onClick={()=>void records.refetch()}><RefreshCw size={14}/>刷新记录</button>}>
    <form className="toolbar" onSubmit={e=>{e.preventDefault();search(text);}}>
      <input className="grow" type="search" value={text} placeholder="粘贴完整回执编号" aria-label="回执编号" onChange={e=>setText(e.target.value)}/>
      <button>查询</button>
      {(receipt||!!pages.length)&&<button type="button" onClick={()=>{setText("");search("");}}>返回最新</button>}
    </form>
    <Banner text={records.error?.message}/>
    {records.isPending?<Spin/>:records.isError?null:!records.data.items?.length?
      <Empty title={receipt?"没有找到这条回执":"暂无投递记录"}/>:
      <div className="hook-history" aria-busy={records.isPlaceholderData}>
        {records.data.items.map(record=>{
          const {status,reason,identifier,work_id}=record;
          const tone=status==="created"?"done":status==="pending"?"queued":["overloaded","unavailable","failed"].includes(status)?"failed":"";
          return <article className="item" key={record.receipt_id}>
            <div className="row-line">
              <Badge tone={tone}>{outcome[status]??status}</Badge>
              <time dateTime={record.created_at}>{time(record.created_at)}</time>
              <small className="grow">{count(record.bytes)} B</small>
              {work_id&&<button className="text-button" onClick={()=>go(`works/${work_id}`)}>{identifier||"打开 Work"} ↗</button>}
            </div>
            <code>{record.receipt_id}</code>
            {reason&&reason!==status&&<p>{reason}</p>}
          </article>;
        })}
      </div>}
    {(pages.length>0||next)&&<div className="actions">
      <button disabled={!pages.length||records.isPlaceholderData} onClick={()=>setPages(pages.slice(0,-1))}><ChevronLeft size={15}/>上一页</button>
      <small>第 {pages.length+1} 页</small>
      <button disabled={!next||records.isPlaceholderData} onClick={()=>next&&setPages([...pages,next])}>下一页<ChevronRight size={15}/></button>
    </div>}
  </Section>;
}

export function TeamWebhook({team,go}:{team:Team;go:Go}){
  const {canAutomate}=useAccess();
  const [showRecords,setShowRecords]=useFilterState("webhook.records",false);
  const endpoint=`/teams/${team.id}/webhook`;
  const result=useQuery({
    queryKey:["workspace","default",endpoint],queryFn:()=>api<Overview>(endpoint),
    retry:false,refetchInterval:10000,gcTime:0,
  });
  const data=result.data;
  const config=data?.config;
  const subscription=!!data?.codex_subscription_required;
  const needsGrant=subscription&&!!config?.enabled&&data?.codex_subscription_ready===false;
  const canEdit=canAutomate&&data?.can_manage&&config&&data.path&&!team.archived&&(!subscription||data.codex_subscription_owner);
  const history=showRecords||!config;
  const overview=data&&<OverviewPanel data={data} go={go} refresh={()=>void result.refetch()} busy={result.isFetching}/>;
  return <div className="settings-view">
    <Back onClick={()=>go(`teams/${team.id}`)}>团队详情</Back>
    <Header title="Team Webhook" description={team.name} avatar={<span className="settings-symbol"><Webhook size={24}/></span>}
      meta={team.archived?<Badge tone="archived">已归档</Badge>:needsGrant?<Badge tone="unknown">等待授权</Badge>:config&&<Badge tone={config.enabled?"published":"unpublished"}>{config.enabled?"已启用":"已停用"}</Badge>}/>
    <Banner text={result.error?.message}/>
    {result.isPending&&<Spin/>}
    {data&&<>
      {team.archived&&<p className="notice">此 Team 已归档，Webhook 暂停接收。</p>}
      {needsGrant&&<p className="notice">当前 Webhook 已停止接收请求，请由订阅所属管理员重新保存配置。</p>}
      {!history&&data.codex_subscription_required&&<p className="notice">{data.codex_subscription_owner?
        "此 Team 会使用你的 ChatGPT 订阅。请启用独立密钥验证，只把 Bearer 密钥交给可信系统。保存时若旧密钥不属于当前账号或授权已失效，系统会重新生成密钥。":
        "此 Team 使用个人 ChatGPT 订阅，须由订阅所属管理员启用独立密钥验证并保存 Webhook。"}</p>}
      {config&&<div className="view-strip">
        <div className="status-tabs" role="group" aria-label="Webhook 页面">
          <button aria-pressed={!history} onClick={()=>setShowRecords(false)}><Settings2 size={15}/>接收配置</button>
          <button aria-pressed={history} onClick={()=>setShowRecords(true)}><History size={15}/>投递记录</button>
        </div>
      </div>}
      {!history&&config&&!canEdit&&<div className="hook-edit"><WebhookRules config={config} needsGrant={needsGrant}/><aside className="stack">{overview}</aside></div>}
      {canEdit&&<div hidden={history}>
        <WebhookEditor endpoint={endpoint} config={config} path={data.path!} overview={overview} subscription={subscription} needsGrant={needsGrant}/>
      </div>}
      {history&&<div className="hook-edit"><DeliveryHistory endpoint={endpoint} go={go}/><aside className="stack">{overview}</aside></div>}
    </>}
  </div>;
}
