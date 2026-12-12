"use client";

import {
  CalendarClock, ChevronLeft, ChevronRight, CircleCheck, Copy, History,
  Pause, Pencil, Play, Plus, Power, Repeat, UserRound, X,
} from "lucide-react";
import { useState } from "react";
import { Authors, Back, Badge, Banner, Empty, FilterSelect, Go, Header, SearchBox, Section, Spin } from "./components";
import { Page, priorities, query, Run, states, useAccess, useData, useFilterState, Work } from "./data";
import { runLabel } from "./run";
import {
  Occurrence, Schedule, scheduleKind, ScheduleList, schedulePath, ScheduleResult, scheduleStates, useScheduleData, useScheduleRequest,
} from "./schedule-data";
import { BlockingItems, ScheduleEditor, ScheduleProof } from "./schedule-editor";
import { ruleLabel, scheduleTime } from "./schedule-time";
import { Assignee } from "./visuals";
import type { Choice } from "./work-fields";

type Props={go:Go;choices:Choice[];name:(id:string)=>string};
const base="works/schedules";
const outcomes:Record<string,string>={created:"已创建",followed_up:"已跟进",skipped:"已跳过",failed:"派发失败",missed:"已错过"};
function StateTag({state}:{state:string}){
  const tone:Record<string,string>={active:"published",paused:"unknown",needs_attention:"failed",finished:"completed",archived:"archived"};
  return <Badge tone={tone[state]}>{scheduleStates[state]||state}</Badge>;
}
function Outcome({item}:{item:Occurrence}){
  const tone:Record<string,string>={created:"published",followed_up:"published",skipped:"archived",failed:"failed",missed:"unknown"};
  return <Badge tone={tone[item.outcome]}>{outcomes[item.outcome]||item.outcome}</Badge>;
}
function Warnings({value:s}:{value:Schedule}){
  return <>
    {(s.consecutive_misses??0)>=2&&<small className="danger">已连续错过 {s.consecutive_misses} 期</small>}
    {(s.consecutive_failures??0)>=2&&<small className="danger">派发后连续 {s.consecutive_failures} 次执行失败</small>}
  </>;
}
function Cursor({pages,next,change}:{pages:string[];next?:string;change:(pages:string[])=>void}){
  if(!pages.length&&!next)return null;
  return <div className="actions schedule-pages">
    <button onClick={()=>change(pages.slice(0,-1))} disabled={!pages.length}><ChevronLeft size={15}/>上一页</button>
    <small>第 {pages.length+1} 页</small>
    <button onClick={()=>next&&change([...pages,next])} disabled={!next}>下一页<ChevronRight size={15}/></button>
  </div>;
}

function ListControl({data}:{data:ScheduleList}){
  const {canControl}=useAccess();
  const {enabled,control_revision,metrics:m}=data;
  const form=useScheduleRequest();
  async function toggle(){
    if(!window.confirm(enabled?"停用全工作区定时派发和额外派发？已入队或启动的执行将继续。":"恢复全工作区定时派发？停用期间的计划时刻不会补发。"))return;
    await form.commit(schedulePath+"/control","POST",{enabled:!enabled,expected_revision:control_revision});
  }
  return <>
    <div className="schedule-stats row-line">
      <Badge tone={enabled?"published":"unknown"}>{enabled?"全局派发已启用":"全局派发已停用"}</Badge>
      {m&&<>
        <span>启用 <strong>{m.active}</strong></span><span>到期 <strong>{m.due}</strong></span>
        <span>排队 <strong>{m.queued}</strong></span>
        {m.oldest_delay_seconds>0&&<span>最长延迟 <strong>{m.oldest_delay_seconds} 秒</strong></span>}
        <span>新建 <strong>{m.created}</strong></span><span>跟进 <strong>{m.followed_up}</strong></span>
        <span>跳过 <strong>{m.skipped}</strong></span><span>错过 <strong>{m.missed}</strong></span>
        <span className={m.failed?"danger":""}>派发失败 <strong>{m.failed}</strong></span>
      </>}
      {canControl&&data.can_manage&&<button type="button" className="subtle" onClick={()=>void toggle()} disabled={form.busy}>
        <Power size={14}/>{enabled?"停用全局派发":"恢复全局派发"}
      </button>}
    </div>
    <Banner text={form.error}/>
  </>;
}

function List({go,choices,name}:Props){
  const {canAutomate}=useAccess();
  const [filter,setFilter]=useFilterState("schedules.filter",{q:"",scope:"",state:"live",assignee_id:""});
  const [pages,setPages]=useFilterState<string[]>("schedules.pages",[]);
  const {q,scope,state,assignee_id}=filter;
  const change=(value:Partial<typeof filter>)=>{setPages([]);setFilter({...filter,...value});};
  const params=query({q,state,assignee_id,action:scope==="follow_up"?"follow_up":scope?"create_work":"",
    kind:scope==="follow_up"?"":scope,limit:"25",cursor:pages.at(-1)});
  const {data,isPending,error}=useScheduleData<ScheduleList>(schedulePath+"?"+params);
  return <>
    <Back onClick={()=>go("works")}>Works</Back>
    <Header title="定时任务" description="安排一次或周期派发，或回到已有 Work 继续跟进。">
      {canAutomate&&data?.can_manage&&<button className="primary" onClick={()=>go("works/new/scheduled")}><Plus size={16}/>新建定时任务</button>}
    </Header>
    <div className="view-strip">
      <div className="status-tabs" role="group" aria-label="任务类型">
        {[["","全部类型"],["once","单次定时"],["cron","周期新建"],["follow_up","定时跟进"]].map(([key,label])=>
          <button aria-pressed={scope===key} key={key} onClick={()=>change({scope:key})}>{label}</button>)}
      </div>
    </div>
    <div className="toolbar">
      <SearchBox label="搜索定时任务" placeholder="搜索计划名称或工作编号" value={q} onChange={q=>change({q})}/>
      <FilterSelect label="计划状态" value={state} icon={CircleCheck} onChange={state=>change({state})}>
        <option value="live">未结束</option><option value="">全部状态</option>
        {Object.entries(scheduleStates).map(([key,label])=><option key={key} value={key}>{label}</option>)}
      </FilterSelect>
      <FilterSelect label="负责人筛选" value={assignee_id} icon={UserRound} onChange={assignee_id=>change({assignee_id})}>
        <option value="">负责人</option>
        {choices.map(c=><option key={c.id} value={c.id}>{c.name}</option>)}
      </FilterSelect>
    </div>
    {isPending&&<Spin/>}<Banner text={error?.message}/>
    {data&&<>
      <ListControl data={data}/>
      {!data.items?.length?<Empty title="没有符合条件的定时任务" detail="可切换到全部状态查阅历史，或在 Work 详情中安排跟进。"/>:
        <div className="work-table">
          <div className="schedule-row schedule-row-head">
            <span>计划与时间规则</span><span>负责人</span><span>状态</span><span>下次派发</span><span>最近结果</span>
          </div>
          {data.items.map(s=>{
            const last=s.last_occurrence;
            return <button key={s.id} className="schedule-row" onClick={()=>go(base+"/"+s.id)}>
              <span className="schedule-summary"><strong>{s.name}</strong><small>{scheduleKind(s)} · {ruleLabel(s.rule)}</small></span>
              <Assignee name={name(s.assignee_id)} kind={s.assignee_type} refUrl={choices.find(c=>c.id===s.assignee_id)?.avatar}/>
              <span><StateTag state={s.state}/></span>
              <span className="schedule-summary">
                <time>{data.enabled?scheduleTime(s.next_fire_at,s.rule.timezone):"全局停用"}</time>
                <small>{s.rule.timezone}</small>
              </span>
              <span className="schedule-summary">{last?<span><Outcome item={last}/> {last.identifier}</span>:"—"}
                <small>{s.reason||last?.reason||last?.run_reason||
                  [last?.run_status&&runLabel({status:last.run_status}),last?.work_status&&states[last.work_status]].filter(Boolean).join(" · ")}</small>
                <Warnings value={s}/>
              </span>
              <ChevronRight size={15} className="row-chevron"/>
            </button>;
          })}
        </div>}
      <Cursor pages={pages} next={data.next_cursor} change={setPages}/>
    </>}
  </>;
}

function Config({value:s}:{value:Schedule}){
  const t=s.template;
  return <div className="schedule-config">
    <div className="property"><span>类型</span><strong>{scheduleKind(s)}</strong></div>
    <div className="property"><span>派发规则</span><span>{ruleLabel(s.rule)}</span></div>
    <div className="property"><span>时区</span><span>{s.rule.timezone}</span></div>
    <Authors value={s}/>
    {s.rule.kind==="cron"&&<>
      <div className="property"><span>日期范围</span><span>{s.rule.start_date||"启用时起"} 至 {s.rule.end_date||"长期"}</span></div>
      <div className="property"><span>重叠处理</span><span>{s.overlap==="skip_unfinished"?"前期工作全部结束后才派发":"有活跃执行就跳过"}</span></div>
    </>}
    {t&&<>
      <h3>Work 模板</h3><strong>{t.title}</strong> <Badge>{priorities[t.priority]}</Badge>
      <p className="pre">{t.description}</p>
      {t.acceptance_criteria&&<p className="pre">验收标准　{t.acceptance_criteria}</p>}
      {t.inputs?.map((r,i)=><p key={i} className="pre">{r.name||r.kind}　{r.content_or_ref}</p>)}
      {(t.environment_ref||t.directory)&&<p>执行环境　{t.environment_ref||"跟随 Agent"} {t.directory}</p>}
    </>}
    {s.instruction&&<><h3>跟进要求</h3><p className="pre">{s.instruction}</p></>}
  </div>;
}

function BlockingRun({id}:{id:string}){
  const {data}=useData<Run>("/runs/"+id);
  return data?<a href={"#/works/"+data.work_id+"/run/"+id}>查看执行 {id.slice(0,8)}</a>:<small>执行 {id.slice(0,8)}</small>;
}

function HistoryRow({record:r,zone}:{record:Occurrence;zone:string}){
  const automatic=r.mode!=="manual";
  const [open,setOpen]=useState(false);
  return <article className="item schedule-history">
    <div className="row-line">
      <Outcome item={r}/>
      <span>{r.kind==="change"?r.actor:automatic?"按计划":["手动额外派发",r.actor].filter(Boolean).join(" · ")}</span>
      <small className="grow">修订 {r.revision}</small>
      <time dateTime={r.decided_at}>{scheduleTime(r.decided_at,zone,true)}</time>
    </div>
    {r.scheduled_for_utc&&automatic&&<small>原定 {r.missed_from&&r.missed_from!==r.scheduled_for_utc&&scheduleTime(r.missed_from,zone)+" 至 "}{scheduleTime(r.scheduled_for_utc,zone)}</small>}
    {r.reason&&<p>{r.reason}</p>}
    {(r.work_id||r.run_id)&&<div className="row-line">
      {r.work_id&&<a href={"#/works/"+r.work_id}>{r.identifier||"打开 Work"} ↗</a>}
      {r.work_status&&<Badge tone={r.work_status}>{states[r.work_status]}</Badge>}
      {r.run_id&&r.work_id&&<a href={"#/works/"+r.work_id+"/run/"+r.run_id}>执行日志 ↗</a>}
      {r.run_status&&<Badge tone={r.run_status}>{runLabel({status:r.run_status})}</Badge>}
      {r.started_at&&<small>开始 {scheduleTime(r.started_at,zone,true)}</small>}
    </div>}
    {r.run_reason&&<p className="muted">{r.run_reason}</p>}
    {!!(r.blocking_work_ids?.length||r.blocking_run_ids?.length)&&<details onToggle={e=>setOpen(e.currentTarget.open)}>
      <summary>查看阻拦项</summary>
      {open&&<div className="row-line">
        {r.blocking_work_ids?.map(w=><a key={w} href={"#/works/"+w}>查看工作 {w.slice(0,8)}</a>)}
        {r.blocking_run_ids?.map(id=><BlockingRun key={id} id={id}/>)}
      </div>}
    </details>}
    {r.snapshot&&<details><summary>查看当时的配置</summary><p>{r.snapshot.name}　<StateTag state={r.snapshot.state}/></p><Config value={r.snapshot}/></details>}
  </article>;
}

function AssociatedWorks({id}:{id:string}){
  const [pages,setPages]=useState<string[]>([]);
  const {data,isPending,error}=useData<Page<Work>>("/works?"+query({schedule_id:id,archived:"true",limit:"20",cursor:pages.at(-1)}));
  return <Section title="关联工作">
    {isPending?<Spin/>:error?<Banner text={error.message}/>:!data?.items?.length?<Empty title="尚未创建工作"/>:
      data.items.map(w=><a key={w.id} href={"#/works/"+w.id} className="schedule-linked">
        <span className="grow">{w.identifier}　{w.title}</span>
        {w.archived&&<Badge>已归档</Badge>}
        <Badge tone={w.status}>{states[w.status]}</Badge><ChevronRight size={14}/>
      </a>)}
    <Cursor pages={pages} next={data?.next_cursor} change={setPages}/>
  </Section>;
}

function HistoryPage({value:s,tab}:{value:Schedule;tab:string}){
  const [pages,setPages]=useFilterState<string[]>("schedule."+tab+".pages",[]);
  const [outcome,setOutcome]=useFilterState("schedule."+tab+".outcome","");
  const params=query({limit:"20",cursor:pages.at(-1),outcome});
  const {data,isPending,error}=useScheduleData<Page<Occurrence>>(schedulePath+"/"+s.id+"/"+tab+"?"+params);
  return <Section title={tab==="changes"?"变更记录":"触发历史"} action={tab==="occurrences"&&
    <select aria-label="筛选触发结果" value={outcome} onChange={e=>{setPages([]);setOutcome(e.target.value);}}>
      <option value="">所有结果</option>
      {Object.entries(outcomes).map(([id,name])=><option key={id} value={id}>{name}</option>)}
    </select>}>
    {isPending?<Spin/>:error?<Banner text={error.message}/>:!data?.items?.length?
      <Empty title={outcome?"没有符合条件的触发记录":"暂无记录"}/>:
      data.items.map(r=><HistoryRow key={r.id} record={r} zone={r.timezone||r.snapshot?.rule.timezone||s.rule.timezone}/>)}
    <Cursor pages={pages} next={data?.next_cursor} change={setPages}/>
  </Section>;
}

function Actions({data,go}:{data:ScheduleResult;go:Go}){
  const {schedule:s}=data;
  const [operation,setOperation]=useState("");
  const form=useScheduleRequest();
  const active=s.state==="active",done=["finished","archived"].includes(s.state);
  const manual=operation==="run-now";
  async function act(op:string){
    const result=await form.commit(schedulePath+"/"+s.id+"/"+op,"POST",
      {expected_revision:s.revision,preview_revision:form.preview?.preview_revision});
    if(result){
      setOperation("");
      if(op==="run-now"&&result.occurrence?.work_id)go("works/"+result.occurrence.work_id);
    }
  }
  function confirm(op:string){
    if(window.confirm((op==="pause"?"暂停计划？恢复时不会补发暂停期间的任务。":"归档计划后不再派发，历史记录会保留。")+"已有工作和已入队的执行不受影响。"))void act(op);
  }
  function inspect(op:string){
    setOperation(op);
    void form.check(()=>({operation:op,schedule_id:s.id,expected_revision:s.revision}));
  }
  return <div className="stack">
    <div className="actions">
      {!done&&<>
        <button disabled={form.busy} onClick={()=>go(base+"/"+s.id+"/edit")}><Pencil size={14}/>编辑计划</button>
        {active?<button disabled={form.busy} onClick={()=>confirm("pause")}><Pause size={14}/>暂停</button>:
          <button disabled={form.busy} onClick={()=>inspect("resume")}><Play size={14}/>恢复</button>}
        {active&&s.action==="create_work"&&s.rule.kind==="cron"&&<button disabled={form.busy||!data.enabled}
          onClick={()=>inspect("run-now")}><Play size={14}/>立即派发一次</button>}
      </>}
      <button disabled={form.busy} onClick={()=>go(base+"/"+s.id+"/copy")}><Copy size={14}/>复制计划</button>
      {s.state!=="archived"&&<button className="danger" disabled={form.busy} onClick={()=>confirm("archive")}>
        <X size={14}/>{done?"归档计划":"取消计划"}</button>}
    </div>
    <Banner text={form.error}/>
    {form.preview&&<div>
      <ScheduleProof preview={form.preview} timezone={s.rule.timezone} kind={s.rule.kind} manual={manual} follow={s.action==="follow_up"}/>
      {manual?<p className="notice">下一期 {scheduleTime(s.next_fire_at,s.rule.timezone)}。如果本次仍在执行，下一期会跳过。{s.overlap==="skip_unfinished"&&"严格模式还要求完成或取消本次工作。"}</p>:
        <p className="notice">仅派发未来时刻，暂停期间不会补发。</p>}
      <div className="actions">
        <button className="primary" disabled={form.busy||form.preview.targets.some(t=>t.outcome==="unavailable")||
          manual&&(!data.enabled||!!data.blockers?.length||!!data.blocking_runs?.length)} onClick={()=>void act(operation)}>
          {manual?"确认额外派发":"确认恢复"}
        </button>
        <button disabled={form.busy} onClick={form.reset}>取消</button>
      </div>
    </div>}
  </div>;
}

function Detail({id,tail,go,choices,name}:Props&{id:string;tail?:string}){
  const {canAutomate}=useAccess();
  const [tab,setTab]=useFilterState("schedule.tab","occurrences");
  const {data,isPending,error}=useScheduleData<ScheduleResult>(schedulePath+"/"+id);
  if(isPending)return <Spin/>;
  if(!data||error)return <><Back onClick={()=>go(base)}>定时任务</Back><Banner text={error?.message}/></>;
  const {schedule:s,work,enabled}=data;
  const canManage=canAutomate&&data.can_manage;
  if(canManage&&(tail==="copy"||tail==="edit")){
    return <ScheduleEditor choices={choices} go={go} enabled={enabled} existing={s} copy={tail==="copy"}
      target={s.action==="follow_up"?work:undefined} back={base+"/"+id}/>;
  }
  return <>
    <Back onClick={()=>go(base)}>定时任务</Back>
    <Header title={s.name} meta={<StateTag state={s.state}/>} description={scheduleKind(s)+" · 修订 "+s.revision}/>
    <Warnings value={s}/>
    {!enabled&&<p className="notice">全局定时派发已停用。恢复时将跳过停用时段。</p>}
    {s.reason&&<p className={s.state==="needs_attention"?"warning":"notice"}>{s.reason}</p>}
    <div className="split schedule-layout">
      <div className="stack">
        {canManage&&<Actions key={s.revision} data={data} go={go}/>}
        <div>
          <div className="view-strip"><div className="status-tabs" role="group" aria-label="计划历史">
            <button aria-pressed={tab==="occurrences"} onClick={()=>setTab("occurrences")}><CalendarClock size={16}/>触发历史</button>
            {s.action==="create_work"&&<button aria-pressed={tab==="works"} onClick={()=>setTab("works")}>关联工作</button>}
            <button aria-pressed={tab==="changes"} onClick={()=>setTab("changes")}><History size={16}/>变更记录</button>
          </div></div>
          {tab==="works"?<AssociatedWorks id={id}/>:<HistoryPage key={tab} tab={tab} value={s}/>}
        </div>
      </div>
      <aside className="stack">
        <Section title="派发规则">
          <div className="property"><span>负责人</span><Assignee name={name(s.assignee_id)} kind={s.assignee_type} refUrl={choices.find(c=>c.id===s.assignee_id)?.avatar}/></div>
          {s.work_id&&<a className="schedule-linked" href={"#/works/"+s.work_id}>{work?.identifier||"原 Work"}　{work?.title} <ChevronRight size={14}/></a>}
          <div className="property"><span>下次派发</span><time>{enabled?scheduleTime(s.next_fire_at,s.rule.timezone):"全局停用"}</time></div>
          <Config value={s}/>
          <BlockingItems value={data}/>
        </Section>
      </aside>
    </div>
  </>;
}

export function Schedules({id,tail,...props}:Props&{id?:string;tail?:string}){
  return id?<Detail key={id+"/"+tail} {...props} id={id} tail={tail}/>:<List {...props}/>;
}

export function ScheduleSource({work:w}:{work:Work}){
  const origin=w.schedule;
  if(!origin)return null;
  return <Section title="定时派发" action={<a className="inline-link" href={"#/"+base+"/"+origin.schedule_id}>{origin.name}<ChevronRight size={14}/></a>}>
    <div className="property"><span>触发方式</span><span>{origin.mode==="manual"?"手动额外派发":"按计划派发"} · 修订 {origin.revision}</span></div>
    <div className="property"><span>时区</span><span>{origin.timezone}</span></div>
    <div className="property"><span>计划时刻</span><time>{scheduleTime(origin.scheduled_for_utc,origin.timezone)}</time></div>
    <div className="property"><span>实际派发</span><time>{scheduleTime(origin.dispatched_at,origin.timezone,true)}</time></div>
    <div className="property"><span>触发记录</span><code>{origin.occurrence_id}</code></div>
  </Section>;
}

export function FollowUpPanel({work:w,go}:{work:Work;go:Go}){
  const {canAutomate}=useAccess();
  const {data,error,isPending}=useScheduleData<ScheduleList>(schedulePath+"?"+query({work_id:w.id,state:"live"}));
  const active=data?.items?.find(s=>s.state==="active");
  const permitted=!w.archived&&!!w.assignee_id&&["todo","in_progress","blocked"].includes(w.status);
  const canManage=canAutomate&&data?.can_manage;
  return <Section title="定时跟进" action={canManage&&<button onClick={()=>go("works/"+w.id+"/template")}><Copy size={13}/>用作定时模板</button>}>
    <Banner text={error?.message}/>
    {isPending?<Spin/>:data&&<>
      {data.items?.map(s=><a key={s.id} href={"#/"+base+"/"+s.id} className="schedule-linked">
        <span className="grow">{s.name}<small>{s.reason||(data.enabled?scheduleTime(s.next_fire_at,s.rule.timezone):"全局停用")}</small></span>
        <StateTag state={s.state}/><ChevronRight size={14}/>
      </a>)}
      {!active&&<p className="muted">{!canManage?"当前没有启用的跟进。":!permitted?"仅待办、进行中或已阻塞且有负责人的未归档工作可启用跟进。":
        "保留本 Work 的编号和讨论，定时请负责人继续处理。"}</p>}
      {canManage&&permitted&&<div className="actions">
        {active?<button onClick={()=>go(base+"/"+active.id+"/edit")}><Pencil size={13}/>编辑跟进</button>:
          <button onClick={()=>go("works/"+w.id+"/follow-up")}><Repeat size={14}/>定时跟进本 Work</button>}
      </div>}
    </>}
  </Section>;
}
