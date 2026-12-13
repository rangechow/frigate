"use client";

import { CalendarClock, ChevronRight, Repeat, Send } from "lucide-react";
import { useRef, useState } from "react";
import { Back, Badge, Banner, Field, Go, Header, PreviewTargets, Section } from "./components";
import { FollowUp, states, Work } from "./data";
import { runLabel } from "./run";
import { Blockers, Schedule, SchedulePreview, schedulePath, useScheduleRequest } from "./schedule-data";
import { initialTiming, makeRule, ScheduleRule, scheduleTime, TimingFields } from "./schedule-time";
import { Assignment, Choice, WorkContent, WorkValues } from "./work-fields";

type Frequency=ScheduleRule["kind"];
type Props = {
  choices:Choice[];go:Go;enabled:boolean;
  existing?:Schedule;copy?:boolean;target?:Work;template?:Work;
  back:string;
  newWork?:{work:WorkValues;change:(v:Partial<WorkValues>)=>void;now:()=>void;kind:Frequency};
};

export function TimingTabs({value,change,immediate,follow=false}:{
  value:Frequency|"now";change:(kind:Frequency)=>void;immediate?:()=>void;follow?:boolean;
}){
  return <div className="view-strip">
    <div className="status-tabs" role="group" aria-label="派发方式">
      {immediate&&<button type="button" aria-pressed={value==="now"} onClick={immediate}><Send size={15}/>立即派发</button>}
      <button type="button" aria-pressed={value==="once"} onClick={()=>change("once")}><CalendarClock size={16}/>{follow?"单次跟进":"指定时间"}</button>
      <button type="button" aria-pressed={value==="cron"} onClick={()=>change("cron")}><Repeat size={16}/>{follow?"周期跟进":"周期重复"}</button>
    </div>
  </div>;
}

export function FollowUpImpact({items,ending=false,stopping=false}:{items?:FollowUp[];ending?:boolean;stopping?:boolean}){
  if(!items?.length)return null;
  return <div className="notice schedule-impact">
    <strong>{stopping?"仅停止将暂停跟进，取消工作将终止跟进。":ending?"将终止以下跟进，重新打开工作不会恢复预约。":"将暂停以下跟进，恢复前需重新预览。"}</strong>
    {items.map(s=><div key={s.id}>
      <a href={"#/works/schedules/"+s.id}>{s.name}</a>
      {s.next_fire_at&&<small>原定 {scheduleTime(s.next_fire_at,s.timezone)}</small>}
    </div>)}
  </div>;
}

export function BlockingItems({value}:{value:Blockers}) {
  const {blockers,blocking_runs}=value;
  if(!blockers?.length&&!blocking_runs?.length)return null;
  return <div className="notice">
    <strong>当前会阻止派发的工作或执行</strong>
    {blockers?.map(w=><a key={w.id} className="work-link schedule-linked" href={"#/works/"+w.id}>
      <span className="grow">{w.identifier} {w.title}</span><Badge tone={w.status}>{states[w.status]}</Badge>
      {w.archived&&<span>恢复归档后处理</span>}<ChevronRight size={14}/>
    </a>)}
    {blocking_runs?.map(r=><a key={r.id} className="work-link schedule-linked" href={"#/works/"+r.work_id+"/run/"+r.id}>
      <span className="grow">{r.config_snapshot?.identity?.name||"查看执行"}</span>
      <Badge tone={r.status}>{runLabel(r)}</Badge><ChevronRight size={14}/>
    </a>)}
  </div>;
}

export function ScheduleProof({preview:p,timezone,kind,follow=false,initial=false,manual=false,paused=false}:{
  preview:SchedulePreview; timezone:string;kind:Frequency;follow?:boolean;initial?:boolean;manual?:boolean;paused?:boolean;
}){
  return <Section title="计划预览" className="schedule-proof">
    <p>{manual?"确认后会额外创建一条真实 Work，原时间表不变。":
      initial?"现在创建一条待办 Work，不启动执行。到点仅在这条 Work 中启动负责人。":
      follow?"每次到点在原 Work 内启动一次负责人执行，沿用原编号和讨论。":
      kind==="once"?"现在只保存计划。到点创建一条待办 Work，派发一次后结束。":"现在只保存计划。每期创建一条独立的待办 Work，分别验收。"}</p>
    {paused&&<p className="notice">保存为暂停，恢复前不会派发。以下时刻仅供参考。</p>}
    <h3>{manual?"本次预览时间":"预计派发时间"} · {timezone}</h3>
    <ol>{p.times?.map(at=><li key={at}><time dateTime={at}>{scheduleTime(at,timezone)}</time></li>)}</ol>
    {!manual&&kind==="cron"&&<small>未来 7 天计划派发 {p.week_count} 次，实际执行还受重叠及资源限制。</small>}
    {p.first_work&&<>
      <h3>工作预览</h3>
      <strong>{p.first_work.title}</strong>
      <p className="pre">{p.first_work.description}</p>
      {p.first_work.acceptance_criteria&&<p className="pre">验收标准　{p.first_work.acceptance_criteria}</p>}
    </>}
    {p.instruction&&<><h3>本轮跟进要求</h3><p className="pre">{p.instruction}</p></>}
    <PreviewTargets preview={p}/>
    <small>{p.codex_subscription_required?"此计划使用个人 ChatGPT 订阅，须由订阅所属管理员保存。":"以普通共享身份派发。"}{follow||initial?"已绑定的工作沿用原版本，未绑定的工作在首次派发时固定版本。":"实际建单时固定最新发布版本，Team 先启动队长。"}</small>
    {p.warnings?.map((w,i)=><p key={i} className="notice">{w}</p>)}
    <BlockingItems value={p}/>
  </Section>;
}

export function ScheduleEditor({choices,go,enabled,existing,copy,target,template,back,newWork}:Props){
  const editing=!!existing&&!copy;
  const follow=!!target||existing?.action==="follow_up";
  const [kind,setKind]=useState<Frequency>(existing?.rule.kind??newWork?.kind??(follow?"once":"cron"));
  const [timing,setTiming]=useState(()=>initialTiming(existing?.rule));
  const [name,setName]=useState(existing?existing.name+(copy?" 副本":""):template?.title??"");
  const [overlap,setOverlap]=useState(existing?.overlap??"skip_active");
  const [shortcut,setShortcut]=useState(false);
  const initial=shortcut&&kind==="once"&&!editing&&!follow;
  const [instruction,setInstruction]=useState(existing?.instruction??(follow?"":"按当前工作目标和验收标准开始处理。"));
  const [paused,setPaused]=useState(editing&&existing.state!=="active");
  const [revision,setRevision]=useState(existing?.revision);
  const [draft,setDraft]=useState<WorkValues>(()=>{
    const w=template??existing?.template;
    return {
      title:w?.title??"", description:w?.description??"", acceptance_criteria:w?.acceptance_criteria??"",
      priority:w?.priority??"none",status:"todo",inputs:w?.inputs??[],assignee_id:w?.assignee_id??"",
      assignee_type:w?.assignee_type??"",environment_ref:w?.environment_ref,directory:w?.directory,
    };
  });
  const work=newWork?.work??draft;
  const form=useScheduleRequest();
  const prepared=useRef<object>({});
  const workRevision=useRef<number|undefined>(undefined);
  const proof=useRef<HTMLDivElement>(null);
  const state=!initial&&paused?"paused":"active";
  const conflict=editing&&existing.revision!==revision;
  const closed=editing&&["archived","finished"].includes(existing.state);
  const targetChanged=!!form.preview&&!!target&&target.revision!==workRevision.current;
  const change=(v:Partial<WorkValues>)=>{
    form.reset();
    if(newWork)newWork.change(v);else setDraft(old=>({...old,...v}));
  };
  function prepare(){
    const {status,...fields}=work;
    const body={
      action:follow||initial?"follow_up":"create_work",name:name.trim(),state,
      rule:makeRule(timing,kind),
      ...(follow?{work_id:target?.id??existing?.work_id,expected_work_revision:target?.revision,instruction}:
        initial?{initial_work:fields,instruction}:{template:fields,overlap:kind==="cron"?overlap:undefined}),
      ...(editing?{expected_revision:revision}:{}),
    };
    workRevision.current=target?.revision;
    prepared.current=body;
    return editing?{...body,operation:"update",schedule_id:existing.id}:body;
  }
  async function inspect(){
    if(closed||conflict)return;
    await form.check(prepare);
    requestAnimationFrame(()=>proof.current?.scrollIntoView({block:"nearest"}));
  }
  async function commit(){
    if(!form.preview||conflict||closed||targetChanged)return;
    const result=await form.commit(editing?schedulePath+"/"+existing.id:schedulePath,editing?"PUT":"POST",
      {...prepared.current,preview_revision:form.preview.preview_revision});
    if(result)go(initial&&result.schedule.work_id?"works/"+result.schedule.work_id:"works/schedules/"+result.schedule.id);
  }
  const title=editing?"编辑定时任务":copy?"复制定时任务":follow?"定时跟进本 Work":newWork?"新建 Work":"新建定时任务";
  const strict=overlap==="skip_unfinished";
  return <>
    <Back onClick={()=>go(back)}>{back==="works"?"Works":back.startsWith("works/schedules")?"定时任务":"工作详情"}</Back>
    <Header title={title}/>
    <form onSubmit={e=>{e.preventDefault();if(!form.preview||targetChanged)void inspect();}}>
      <fieldset className="schedule-form" disabled={form.busy}>
        <TimingTabs value={kind} follow={follow} immediate={newWork?.now} change={k=>{form.reset();setKind(k);}}/>
        {!enabled&&<p className="notice">全局定时派发已停用。启用前不会自动派发。</p>}
        {closed?<div className="warning">计划已经结束或归档，无法继续编辑。<a href={"#/"+back}>返回查看计划</a></div>:
          conflict&&<div className="warning">计划已更新到修订 {existing.revision}，本地草稿已保留。请先
            <a href={"#/"+back} target="_blank" rel="noopener">核对最新配置</a>。继续使用草稿并保存会覆盖最新配置。
            <div className="actions"><button type="button" onClick={()=>{
              form.reset();
              setRevision(existing.revision);
              setPaused(existing.state!=="active");
            }}>保留草稿并按最新修订重新检查</button><button type="button" onClick={()=>go(back)}>放弃草稿</button></div>
          </div>}
        <div className="split schedule-layout">
          <div className="stack">
            <Section title="派发计划">
              {kind==="once"&&!follow&&!editing&&<Field label="何时创建 Work">
                <select value={initial?"now":"later"} onChange={e=>{form.reset();setShortcut(e.target.value==="now");}}>
                  <option value="later">到时新建</option><option value="now">现在建单，到点启动</option>
                </select>
              </Field>}
              <Field label="计划名称"><input required value={name} placeholder={follow?"例如，每天核对供应商报价":"例如，构建日报"} onChange={e=>{form.reset();setName(e.target.value);}}/></Field>
              <TimingFields kind={kind} value={timing} follow={follow} change={v=>{form.reset();setTiming(t=>({...t,...v}));}}/>
              {kind==="cron"&&!follow&&<div className="schedule-policy">
                <Field label="前期工作未结束时"><select value={overlap} onChange={e=>{form.reset();setOverlap(e.target.value as typeof overlap);}}>
                  <option value="skip_active">有活跃执行就跳过</option>
                  <option value="skip_unfinished">前期工作全部结束后才派发</option>
                </select></Field>
                <small>同计划历次工作及子任务有排队、执行中或待核对的 Run 时跳过本期。
                  {strict?"所有根工作都要完成或取消，已归档但未关闭的工作也会拦截。":"没有活跃执行时，待验收和已阻塞的工作不会拦截。"}跳过后不补发。</small>
              </div>}
            </Section>
            {(follow||initial)&&<Section title="跟进要求">
              {target&&<p className="notice"><a href={"#/works/"+target.id}>{target.identifier}　{target.title}</a>　<Badge tone={target.status}>{states[target.status]}</Badge></p>}
              {initial&&<p className="notice">保存后立即获得编号，可以先补充资料。提前派发给负责人将暂停本次预约。</p>}
              <Field label="到点请负责人做什么"><textarea rows={4} required value={instruction} placeholder="请核对最新回复并更新原表" onChange={e=>{form.reset();setInstruction(e.target.value);}}/></Field>
              <small>原 Work 或子任务仍有活跃执行时，{kind==="once"?"本次转为需处理，请改期。":"本轮跳过。"}进入待验收会暂停跟进，关闭工作后终止。</small>
            </Section>}
            {!initial&&<p className="muted schedule-hint">可使用 <code>{"{{scheduled_date}}"}</code> 和 <code>{"{{scheduled_at}}"}</code> 插入计划日期和带时区的计划时刻。</p>}
            {!follow&&<WorkContent work={work} change={change} scheduled/>}
          </div>
          <aside className="stack">
            {!follow&&<Section title="分配"><Assignment work={work} change={change} choices={choices} scheduled/></Section>}
            <div ref={proof}>
              {targetChanged&&<p className="warning">原 Work 已更新，请核对最新工作内容并重新预览。</p>}
              {form.preview&&!targetChanged&&!conflict&&!closed&&<ScheduleProof preview={form.preview} timezone={timing.timezone.trim()} kind={kind} follow={follow} initial={initial} paused={state!=="active"}/>}
              <Banner text={form.error}/>
              <div className="panel schedule-submit">
                {!initial&&<label className="inline"><input type="checkbox" checked={paused} onChange={e=>{form.reset();setPaused(e.target.checked);}}/>保存为暂停</label>}
                <small>{initial?"立即建单，到点再启动负责人。":state!=="active"?"保存后需要手动恢复才会派发。":follow?"保持原工作编号、讨论与验收目标。":"到点后创建独立 Work。预览不会派发。"}</small>
                <div className="actions">
                  {!form.preview||targetChanged||conflict||closed?<button className="primary" disabled={form.busy||conflict||closed}>{form.busy?"检查中…":"预览并确认"}</button>:<>
                    <button type="button" className="primary" disabled={form.busy||form.preview.targets.some(t=>t.outcome==="unavailable")} onClick={()=>void commit()}>
                      {form.busy?"保存中…":initial?"创建 Work 并预约":paused?"保存为暂停":editing&&existing.state==="active"?"确认保存":"保存并启用"}
                    </button>
                    <button type="button" onClick={form.reset}>返回修改</button>
                  </>}
                </div>
              </div>
            </div>
          </aside>
        </div>
      </fieldset>
    </form>
  </>;
}
