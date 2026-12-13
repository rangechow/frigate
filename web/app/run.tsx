"use client";
import {useEffect, useRef, useState} from "react";
import {scheduleTime} from "./schedule-time";
import {ChevronDown, ShieldQuestion, MessagesSquare, Play} from "lucide-react";
import {api, date, engineName, type EventLine, type FollowUp, type Interaction, live, type Preview, type Question, type RetryPreview, type Run, useAccess, useData, useOperator} from "./data";
import {Avatar, Badge, Banner, Field, PreviewTargets, Spin, useSave} from "./components";

const triggerLabels:Record<string,string>={
  scheduled_follow_up:"定时跟进",
  mention:"提及",member_reply:"成员回报",reply:"回复",thread:"继续讨论",assignee:"负责人",assignment:"工作分配",comment:"评论触发",debug:"对话测试",retry:"重试",manual:"手动启动",children_closed:"子工作结束",
};
const eventLabels:Record<string,string>={
  ready:"启动器就绪",accepted:"已接收",started:"开始执行",usage:"用量",observation:"状态核对",interaction:"等待操作",interaction_expired:"请求过期",interaction_result:"操作结果",
  session:"会话",text:"输出",diagnostic:"诊断",tool:"工具",terminal:"执行结果",action:"协作操作",action_error:"操作失败",
};
export function runLabel(r:Pick<Run,"status"|"execution_observation"|"cancellation_requested_at"|"interactions">){
  if(r.execution_observation==="unknown"||r.status==="unknown")return "状态待确认";
  if(r.cancellation_requested_at&&live(r))return "正在停止";
  const waiting=r.interactions?.find(i=>i.status==="pending");
  if(waiting)return waiting.kind==="approval"?"等待审批":"等待回答";
  return ({queued:"排队",dispatched:"启动中",running:"执行中",completed:"正常结束",failed:"失败",cancelled:"已停止"} as Record<string,string>)[r.status]??r.status;
}
function EventContent({event}:{event:EventLine}){
  const payload=event.payload;
  if(!payload || typeof payload!=="object")return <pre>{String(payload??"")}</pre>;
  const fields=payload as Record<string,unknown>;
  let summary=fields.error || fields.text || fields.result;
  if(event.type==="session")summary="已关联执行会话";
  if(event.type==="tool"&&fields.tool&&typeof fields.tool==="object"){
    const tool=fields.tool as Record<string,unknown>;
    const phases:Record<string,string>={started:"开始",completed:"完成",failed:"失败"};
    summary=[tool.name,phases[String(tool.phase)],typeof tool.duration_ms==="number"?tool.duration_ms+" ms":""].filter(Boolean).join(" · ");
  }
  if(event.type==="usage"&&fields.usage&&typeof fields.usage==="object"){
    const usage=fields.usage as Record<string,unknown>;
    summary="输入 "+(usage.input_tokens??"—")+" · 输出 "+(usage.output_tokens??"—")+" tokens";
  }
  if(event.type==="action"){
    if("recorded" in fields)summary="已记录队长决策";
    if("entity" in fields && fields.entity && typeof fields.entity==="object"){
      const entity=fields.entity as Record<string,unknown>;
      summary=entity.content || entity.title;
    }
    if("content_or_ref" in fields)summary=fields.name || fields.content_or_ref;
  }
  if(typeof summary!=="string"||!summary)return <pre>{JSON.stringify(payload,null,2)}</pre>;
  return <>
    <p className="pre">{summary}</p>
    <details className="event-raw"><summary>事件数据</summary><pre>{JSON.stringify(payload,null,2)}</pre></details>
  </>;
}

const allowsMultiple=(q:Question)=>q.multiSelect??q.allowMultiple??q.allow_multiple??false;
function AnswerControls({question:q,index}:{question:Question;index:number}){
  const multiple=allowsMultiple(q);
  const fixed=q.intent?.kind==="approval";
  const custom=!fixed&&(q.allowCustom??q.allow_custom??true);
  const [writeIn,setWriteIn]=useState(!q.options?.length);
  return <fieldset>
    <legend>{q.header||"问题 "+(index+1)}</legend>
    <p className="pre">{q.question||q.text||q.prompt}</p>
    {q.detail&&<p className="pre">{q.detail}</p>}
    {q.options?.filter(option=>!fixed||option.label!==q.intent?.always).map((option,i)=><label className="answer-option" key={i}>
      <input type={multiple?"checkbox":"radio"} name={"choice-"+index} value={option.value??option.label} onChange={()=>{if(!multiple)setWriteIn(false);}}/>
      <span>{option.label}{option.description&&<small>{option.description}</small>}</span>
    </label>)}
    {custom&&!!q.options?.length&&!multiple&&<label className="answer-option">
      <input type="radio" name={"choice-"+index} value="" onChange={()=>setWriteIn(true)}/>自定义回答
    </label>}
    {custom&&(multiple||writeIn)&&<Field label={q.options?.length?"补充回答":"回答"}><textarea name={"custom-"+index} rows={2} maxLength={3000}/></Field>}
  </fieldset>;
}
function Request({run,request}:{run:Run;request:Interaction}){
  const me=useOperator().data;
  const {save,error,pending,setError}=useSave();
  const {kind,payload,expires_at}=request;
  const approval=kind==="approval";
  const questions=payload?.questions??[];
  const requiresApproval=approval||questions.some(q=>q.intent?.kind==="approval");
  const permitted=me?.can_approve||(!requiresApproval&&!!me&&run.principal_id===me.id);
  const [expired,setExpired]=useState(()=>Date.parse(expires_at)<=Date.now());
  const send=(body:object)=>save("/runs/"+run.id+"/interactions/"+encodeURIComponent(request.id)+"/answer","POST",
    {execution_instance:run.execution_instance,...body});
  useEffect(()=>{
    const timer=setTimeout(()=>setExpired(true),Math.max(0,Date.parse(expires_at)-Date.now()));
    return ()=>clearTimeout(timer);
  },[expires_at]);
  if(expired)return <p className="muted">交互请求已过期。</p>;
  return <form className="interaction" onSubmit={e=>{
    e.preventDefault();
    if(approval||pending||!permitted||expired)return;
    const data=new FormData(e.currentTarget);
    const answers=questions.map((q,i)=>({id:q.id,selected:data.getAll("choice-"+i).map(String).filter(Boolean),custom:String(data.get("custom-"+i)??"").trim()||undefined}));
    if(!answers.length||answers.some(a=>!a.custom&&!a.selected.length)){setError("请填写每一个问题。");return;}
    if(answers.some((a,i)=>a.custom&&a.selected.length&&!allowsMultiple(questions[i]))){
      setError("单选问题请选择一个选项或仅填写自定义回答。");return;
    }
    void send({answers});
  }}>
    <div className="row-line">
      {approval?<ShieldQuestion size={17}/>:<MessagesSquare size={17}/>}
      <strong>{requiresApproval?"工具调用审批":"等待回答"}</strong>
      <small>截止 {date(expires_at)}</small>
    </div>
    <p className="muted">{run.config_snapshot.identity.name} · {payload?.target||payload?.environment_ref||run.actual?.environment_ref||run.plan_snapshot?.environment.ref||"默认环境"}</p>
    {approval&&<>
      <p><b>{payload?.tool_name||"工具调用"}</b></p>
      {payload?.call_id&&<small>调用 ID · {payload.call_id}</small>}
      {payload?.reason&&<p className="pre">{payload.reason}</p>}
      {payload?.arguments!=null&&<pre>{JSON.stringify(payload.arguments,null,2)}</pre>}
    </>}
    {!permitted?<p>请联系有权限的操作者处理。</p>:<>
      {!approval&&<>
        {questions.map((q,i)=><AnswerControls question={q} index={i} key={q.id}/>)}
        <small>回答会直接发给本次执行，请勿填写密码、令牌或密钥。</small>
      </>}
      <Banner text={error}/>
      <div className="actions">{approval?<>
        <button type="button" disabled={pending} onClick={()=>void send({outcome:"rejected"})}>拒绝</button>
        <button type="button" className="primary" disabled={pending} onClick={()=>void send({outcome:"allowed-once"})}>仅允许本次</button>
      </>:<>
        <button type="button" disabled={pending} onClick={()=>void send({outcome:"cancelled"})}>取消回答</button>
        <button className="primary" disabled={pending||!questions.length}>发送回答</button>
      </>}</div>
    </>}
  </form>;
}

// Redispatch belongs to the Work. It never reuses a previous operator's Run.
export function Redispatch({workID,label="重新派发",followUp}:{workID:string;label?:string;followUp?:FollowUp}){
  const [preview,setPreview]=useState<Preview>();
  const [loading,setLoading]=useState(false);
  const {save,pending,error,setError}=useSave();
  const path="/works/"+workID+"/rerun";
  async function check(){
    setError("");setLoading(true);
    try{setPreview(await api<Preview>(path+"/preview-trigger","POST"));}
    catch(e){setError((e as Error).message);}
    finally{setLoading(false);}
  }
  return <>
    {!preview&&<button type="button" disabled={loading} onClick={()=>void check()}><Play size={13}/>{loading?"预览中…":label}</button>}
    <Banner text={error}/>
    {preview&&<div className="notice">
      <p>将以当前身份启动该 Work 的现任负责人，使用新的执行会话。</p>
      {followUp&&<p>提前派发会暂停跟进「{followUp.name}」。</p>}
      <PreviewTargets preview={preview}/>
      <div className="actions">
        <button type="button" disabled={pending} onClick={()=>setPreview(undefined)}>取消</button>
        <button type="button" className="primary" disabled={pending||!preview.targets.some(t=>t.outcome==="enqueued")} onClick={async()=>{
          await save(path,"POST",{preview_revision:preview.preview_revision});
          setPreview(undefined);
        }}>确认派发</button>
      </div>
    </div>}
  </>;
}

function Retry({run,close}:{run:Run;close:()=>void}){
  const {data,error,isPending}=useData<RetryPreview>("/runs/"+run.id+"/retry-preview");
  const update=useSave();
  return <div className="notice">
    <strong>重试历史执行</strong>
    {isPending&&<Spin/>}
    <Banner text={error?.message||update.error}/>
    {data&&<>
      <p>{run.config_snapshot.identity.name}{data.version_no?" · v"+data.version_no:""}</p>
      {data.environment_ref&&<p>{data.environment_ref} · {data.directory}</p>}
      <p>{data.has_snapshot?"沿用原始执行输入。":"原执行尚未冻结输入，将按保留的触发重新组装。"}</p>
      {data.warning&&<p>{data.warning}</p>}
      {!!data.operations?.length&&<details><summary>已提交 {data.operations.length} 项操作</summary>
        {data.operations.map(op=><p key={op.id}>{op.type} · {op.object_id||op.id}</p>)}
      </details>}
      <p className="muted">重试会新建执行记录，已产生的外部改动不会回滚。</p>
    </>}
    <div className="actions"><button type="button" onClick={close}>返回</button>
      <button className="primary" disabled={!data||!!error||update.pending} onClick={async()=>{
        if(await update.save("/runs/"+run.id+"/rerun","POST"))close();
      }}>确认重试</button></div>
  </div>;
}
function Evidence({run:r}:{run:Run}){
  const plan=r.plan_snapshot;
  const actual=r.actual;
  const triggers=plan?.task?.triggers??r.triggers;
  return <div className="run-evidence">
    <small>Run · {r.id}</small>
    {r.actor_name&&<p>发起人 · {r.actor_name}</p>}
    {!!r.version_no&&<a href={`#/agents/${r.agent_id}/v${r.version_no}`}>查看本次配置 · v{r.version_no} ↗</a>}
    {r.work_id&&<a href={`#/works/${r.work_id}/run/${r.id}`}>打开关联 Work ↗</a>}
    {r.schedule&&<>
      <a href={"#/works/schedules/"+r.schedule.schedule_id}>{r.schedule.name} · 修订 {r.schedule.revision} ↗</a>
      <p>计划 {scheduleTime(r.schedule.scheduled_for_utc,r.schedule.timezone)}</p>
      <p>派发 {scheduleTime(r.schedule.dispatched_at,r.schedule.timezone,true)}</p>
    </>}
    {r.protocol&&<p>协议 v{r.protocol}{r.protocol===2&&" · "+engineName(plan?.runtime.engine||r.config_snapshot.execution.engine)}{plan?.runtime.profile&&" · "+plan.runtime.profile}</p>}
    {plan&&<>
      <p>计划 · {plan.runtime.model.ref} / {plan.environment.ref} · {plan.environment.access==="write"?"读写":"只读"}</p>
      {plan.environment.directory&&<p>{plan.environment.directory}</p>}
      {plan.session?.reason&&<p>会话选择 · {plan.session.reason}</p>}
    </>}
    {actual&&<>
      <p>实际 · {actual.model} / {actual.environment_ref}</p>
      {actual.directory&&<p>{actual.directory}</p>}
      <p>{actual.resumed?"恢复会话":"新建会话"}{actual.session_id&&" · "+actual.session_id}</p>
    </>}
    {r.accepted_at&&<p>已接收 {date(r.accepted_at)} · {r.started_at?"开始 "+date(r.started_at):"未确认开始"}</p>}
    {!!triggers?.length&&<details><summary>本轮请求 · {triggers.length}</summary>
      {triggers.map((trigger,i)=><p key={i} className="pre">
        <strong>{triggerLabels[trigger.source||trigger.type]??trigger.type}</strong> {trigger.content}
      </p>)}
    </details>}
    {r.resolved_by&&<p>核对人 · {r.resolved_by}</p>}
  </div>;
}

export function RunRow({run,focus=false}:{run:Run;focus?:boolean}) {
  const {operator:me,readOnly}=useAccess();
  const [open,setOpen]=useState(focus);
  const row=useRef<HTMLDivElement>(null);
  useEffect(()=>{if(focus)row.current?.scrollIntoView({block:"center"});},[focus]);
  const [events,setEvents]=useState<EventLine[]>([]);
  const [more,setMore]=useState(0);
  const [retry,setRetry]=useState(false);
  const {save,pending,error}=useSave();
  const cleared=run.transcript_cleared_at;
  const data=useData<{items:EventLine[];next_sequence:number}>(`/runs/${run.id}/events?after_sequence=${more}`,open&&!cleared);
  const unknown=run.execution_observation==="unknown";
  const retryable=!readOnly&&!unknown&&run.failure_reason!=="follow_up_invalidated"&&["failed","cancelled"].includes(run.status);
  const canRetry=run.can_retry??(!!me&&me.id===run.principal_id&&me.scope===run.permission_scope);
  const waiting=run.interactions?.filter(x=>x.status==="pending")??[];
  const canResolve=!readOnly&&unknown&&me?.can_resolve;
  const canStop=!readOnly&&live(run)&&!run.cancellation_requested_at&&!unknown;
  useEffect(()=>{
    if(cleared){setEvents([]);return;}
    if(!data.data)return;
    const incoming=data.data.items;
    setEvents(old=>[...new Map([...old,...incoming].map(e=>[e.sequence,e])).values()].sort((a,b)=>a.sequence-b.sequence));
  },[data.data,cleared]);
  useEffect(()=>{if(open&&data.data?.items.length===100)setMore(data.data.next_sequence);},[open,data.data]);
  return <div ref={row} className="run-row">
    <div className="row-line">
      <button type="button" className="run-toggle" aria-expanded={open} onClick={()=>setOpen(!open)}>
        <Avatar name={run.config_snapshot.identity.name} refUrl={run.config_snapshot.identity.avatar_ref}/>
        <span className="run-meta">
          <strong>{run.config_snapshot.identity.name}{run.version_no?` · v${run.version_no}`:""}</strong>
          <small>{run.schedule&&run.trigger_type==="assignment"?"定时派发":triggerLabels[run.trigger_type]??run.trigger_type} · {date(run.created_at)}</small>
        </span>
        <Badge tone={unknown?"unknown":run.cancellation_requested_at&&live(run)?"stopping":waiting.length?"unknown":run.status}>{runLabel(run)}</Badge>
        <ChevronDown size={15}/>
      </button>
      {canStop&&<button disabled={pending} onClick={()=>void save(`/runs/${run.id}/cancel`,"POST")}>停止</button>}
      {retryable&&<button disabled={pending||!canRetry} onClick={()=>setRetry(!retry)}>重试</button>}
    </div>
    <Banner text={error||(!run.resolved_by?run.error:undefined)}/>
    {run.wait_reason&&run.status==="queued"&&<p className="muted">{run.wait_reason}</p>}
    {retryable&&!canRetry&&me&&<>
      <p className="muted">重试需要原执行者身份及有效的原授权。</p>
      {run.work_id&&<Redispatch workID={run.work_id}/>}
    </>}
    {cleared&&<p className="muted">执行日志已按保留策略清理 · {date(cleared)}</p>}
    {run.resolved_by&&<p className="muted">人工核对 · {run.error}</p>}
    {unknown&&<p className="muted">未取得终态，已保留执行槽位。请先核实实际执行情况。</p>}
    {canResolve&&<ResolveExecution run={run}/>}
    {retry&&canRetry&&retryable&&<Retry run={run} close={()=>setRetry(false)}/>}
    {canStop&&waiting.map(request=><Request key={request.id} run={run} request={request}/>)}
    {open&&<div className="transcript">
      <Evidence run={run}/>
      {run.debug_message&&<p><b>输入</b> {run.debug_message}</p>}
      {run.result&&<p className="pre">{run.result}</p>}
      {!cleared&&<>
        {data.isLoading&&<Spin/>}
        <Banner text={data.error?.message}/>
        {events.map(e=><div key={e.sequence}><small>{eventLabels[e.type]??e.type} · {date(e.created_at)}</small><EventContent event={e}/></div>)}
        {!events.length&&!run.result&&!data.isLoading&&<p className="muted">暂无执行事件</p>}
      </>}
    </div>}
  </div>;
}

export function ResolveExecution({run}:{run:Pick<Run,"id"|"execution_instance">}){
  const [open,setOpen]=useState(false);
  const [outcome,setOutcome]=useState("");
  const [reason,setReason]=useState("");
  const {save,pending,error}=useSave();
  if(!open)return <button onClick={()=>setOpen(true)}>记录已核实的终态</button>;
  return <form className="notice" onSubmit={async e=>{
    e.preventDefault();
    if(await save(`/runs/${run.id}/resolve`,"POST",{status:outcome,reason,execution_instance:run.execution_instance}))setOpen(false);
  }}>
    <p>执行实例 · {run.execution_instance}</p>
    <p>请先在执行端核实结果。记录终态会释放预留的并发额度和工作区。</p>
    <Field label="实际终态"><select value={outcome} required onChange={e=>setOutcome(e.target.value)}>
      <option value="">选择核实结果</option><option value="cancelled">已停止</option>
      <option value="failed">失败</option><option value="completed">正常结束</option>
    </select></Field>
    <Field label="核实依据"><input required value={reason} onChange={e=>setReason(e.target.value)}/></Field>
    <Banner text={error}/>
    <div className="actions">
      <button type="button" disabled={pending} onClick={()=>setOpen(false)}>返回</button>
      <button className="primary" disabled={pending||!reason.trim()||!outcome}>保存终态</button>
    </div>
  </form>;
}
