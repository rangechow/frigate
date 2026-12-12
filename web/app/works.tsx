"use client";
import { Redispatch, RunRow } from "./run";
import { ScheduleAccess, schedulePath, useScheduleData } from "./schedule-data";
import { FollowUpImpact, ScheduleEditor, TimingTabs } from "./schedule-editor";
import { FollowUpPanel, ScheduleSource, Schedules } from "./schedules";
import { scheduleTime } from "./schedule-time";
import { WebhookSource } from "./webhook";
import { useRef, useState } from "react";
import {
  Archive, ArrowDown, ArrowUp, ArrowUpDown, ChartNoAxesColumnIncreasing,
  CalendarClock, Check, ChevronRight, Columns3, History, List, Pencil, Plus,
  Repeat, Reply, Send, Square, UserRound, Webhook,
} from "lucide-react";
import { Assignee, Priority, StatusIcon } from "./visuals";
import { ArchiveFilter, Authors, Back, developerRequired, FilterSelect, ReadOnlyNotice, SearchBox, WriteButton } from "./components";
import { Activity, Agent, api, Artifact, Binding, Comment, date, FollowUp, live, Preview, priorities, query, Reference, Run, states, Status, Team, useAccess, useData, useFilterState, usePage, Work } from "./data";
import { assigneeKey, Assignment, Choice, ReferenceForm, referenceNames, WorkContent, WorkValues } from "./work-fields";
import { Avatar, Badge, Banner, Empty, Field, Go, Header, PreviewTargets, Section, Spin, useSave } from "./components";

type DraftComment={content:string;parent_comment_id:string;mentions:Choice[];comment_type:string;suppress_agent_ids:string[];selected_target_contexts:Record<string,string>};
const blankComment=():DraftComment=>({content:"",parent_comment_id:"",mentions:[],comment_type:"comment",suppress_agent_ids:[],selected_target_contexts:{}});
const stateOptions=Object.entries(states) as [Status,string][];
const priorityOptions=Object.entries(priorities);

export function Works({id,mode,tail,go}:{id?:string;mode?:string;tail?:string;go:Go}){
  const {readOnly,canAutomate}=useAccess();
  const [search,setSearch]=useFilterState("works.search","");
  const [filter,setFilter]=useFilterState("works.status","");
  const [priority,setPriority]=useFilterState("works.priority","");
  const [assignee,setAssignee]=useFilterState("works.assignee","");
  const [board,setBoard]=useFilterState("works.board",false);
  const [sort,setSort]=useFilterState<{key:"updated_at"|"priority"|"identifier";descending:boolean}>("works.sort",{key:"updated_at",descending:true});
  const [archived,setArchived]=useFilterState("works.archived",false);
  const [source,setSource]=useFilterState("works.source","");
  const [follow,setFollow]=useFilterState("works.follow",false);
  const special=mode==="template"||mode==="follow-up"||mode==="scheduled";
  const access=useScheduleData<ScheduleAccess>(schedulePath+"?limit=1",!readOnly&&(special||id==="new"&&mode!=="child"));
  const list=usePage<Work>("/works?"+query({q:search,priority,assignee_id:assignee,archived:archived?"true":undefined,source,has_follow_up:follow?"true":undefined}),!id);
  const agents=usePage<Agent>("/agents?archived=true");
  const teams=usePage<Team>("/teams?archived=true");
  const detail=useData<Work>(`/works/${id}`,!!id&&id!=="new"&&id!=="schedules");
  const choices:Choice[]=[
    ...(agents.data??[]).filter(a=>!!a.published_version_id&&!a.archived).map(a=>({id:a.id,type:"agent" as const,name:a.identity.name,avatar:a.identity.avatar_ref})),
    ...(teams.data??[]).filter(t=>!t.archived).map(t=>({id:t.id,type:"team" as const,name:t.name,avatar:t.avatar_ref})),
  ];
  const name=(id:string)=>agents.data?.find(a=>a.id===id)?.identity.name??teams.data?.find(t=>t.id===id)?.name??"未分配";
  if(id==="schedules")return <Schedules id={mode} tail={tail} go={go} choices={choices} name={name}/>;
  if(readOnly&&(id==="new"||special))return <ReadOnlyNotice back={id==="new"?"works":"works/"+id} label="工作"/>;
  if(special&&(!canAutomate||!access.data?.can_manage))return access.isPending?<Spin/>:<Banner text={access.error?.message||"当前账号不能管理定时任务。"}/>;
  if(id==="new"&&mode==="scheduled")return <ScheduleEditor key="scheduled" choices={choices} go={go} enabled={!!access.data?.enabled} back="works/schedules"/>;
  if(id==="new")return <WorkEditor access={access.data} key={`${mode}/${tail}`} go={go} choices={choices} preselected={choices.find(c=>c.id===tail&&c.type===mode)} parent={mode==="child"?tail:undefined} defaultStatus={mode==="status"&&stateOptions.some(([key])=>key===tail)?tail as Status:undefined}/>;
  if(id){
    if(detail.isPending)return <Spin/>;
    if(!detail.data)return <Banner text={detail.error?.message}/>;
    if(mode==="template"||mode==="follow-up")return <ScheduleEditor key={id+mode} choices={choices} go={go}
      enabled={!!access.data?.enabled} back={"works/"+id} target={mode==="follow-up"?detail.data:undefined}
      template={mode==="template"?detail.data:undefined}/>;
    if(mode==="edit"&&!readOnly&&!detail.data.archived)return <WorkEditor key={id} initial={detail.data} go={go} choices={choices}/>;
    return <WorkDetail key={id+mode+tail} focusRun={mode==="run"?tail:undefined} work={detail.data} go={go} choices={choices} name={name}/>;
  }
  const items=list.data??[];
  const hasFilters=!!(search||priority||assignee||filter||archived||source||follow);
  const rows=items.filter(w=>!filter||w.status===filter);
  const rank=Object.keys(priorities);
  rows.sort((a,b)=>{
    const delta=sort.key==="priority"
      ? rank.indexOf(a.priority)-rank.indexOf(b.priority)
      : sort.key==="identifier"
        ? a.identifier.localeCompare(b.identifier,undefined,{numeric:true})
        : Date.parse(a.updated_at)-Date.parse(b.updated_at);
    return sort.descending?-delta:delta;
  });
  function sortHeading(key:typeof sort.key,title:string){
    const active=sort.key===key;
    const Icon=!active?ArrowUpDown:sort.descending?ArrowDown:ArrowUp;
    return <button type="button" className={active?"sorted":""}
      title={active&&sort.descending?"升序排列":"降序排列"}
      onClick={()=>setSort({key,descending:active?!sort.descending:true})}>
      {title}<Icon size={13}/>
    </button>;
  }
  const clear=()=>{setSearch("");setFilter("");setAssignee("");setPriority("");setArchived(false);setSource("");setFollow(false);};
  const selectStatus=(value:string)=>{setFilter(value===filter?"":value);};
  return <>
    <Header title="Works" count={list.data?items.length:undefined}>
      <WriteButton className="primary" onClick={()=>go("works/new")}><Plus size={16}/>新建 Work</WriteButton>
    </Header>
    <div className="view-strip">
      <div className="status-tabs" role="group" aria-label="状态筛选">
        <button aria-pressed={!filter} onClick={()=>selectStatus("")}>全部工作</button>
        {stateOptions.map(([key,label])=>{
          const count=items.filter(w=>w.status===key).length;
          return <button key={key} aria-pressed={filter===key} onClick={()=>selectStatus(key)}>
            <StatusIcon tone={key}/>{label}{count>0&&<small>{count}</small>}
          </button>;
        })}
      </div>
    </div>
    <div className="toolbar">
      <SearchBox label="搜索 Work" placeholder="搜索标题或编号" value={search} onChange={setSearch}/>
      <FilterSelect label="优先级筛选" icon={ChartNoAxesColumnIncreasing} value={priority} onChange={setPriority}>
        <option value="">优先级</option>{priorityOptions.map(([key,txt])=><option key={key} value={key}>{txt}</option>)}
      </FilterSelect>
      <FilterSelect label="负责人筛选" icon={UserRound} value={assignee} onChange={setAssignee}>
        <option value="">负责人</option>{choices.map(c=><option key={c.id} value={c.id}>{c.name}</option>)}
      </FilterSelect>
      <FilterSelect label="创建来源" value={source} icon={Webhook} onChange={setSource}>
        <option value="">创建来源</option><option value="manual">手动创建</option>
        <option value="webhook">仅 Webhook</option><option value="scheduled">定时派发</option>
      </FilterSelect>
      <button className="archive-filter" type="button" aria-pressed={follow} onClick={()=>setFollow(!follow)}>
        <Repeat size={15}/>有跟进
      </button>
      <ArchiveFilter checked={archived} onChange={setArchived}/>
      {hasFilters&&<button type="button" className="subtle reset-filters" onClick={clear}>清除筛选</button>}
      <div className="segmented" role="group" aria-label="显示方式">
        <button aria-pressed={!board} onClick={()=>setBoard(false)}><List size={16}/>列表</button>
        <button aria-pressed={board} onClick={()=>setBoard(true)}><Columns3 size={15}/>看板</button>
        <button aria-pressed={false} onClick={()=>go("works/schedules")}><CalendarClock size={15}/>定时任务</button>
      </div>
    </div>
    <Banner text={list.error?.message}/>
    {list.isPending?<Spin/>:list.isError?null:
      board?<div className="board">{stateOptions.filter(([key])=>!filter||key===filter).map(([key,txt])=>{
        const column=rows.filter(w=>w.status===key);
        return <section className={`lane ${key}`} key={key}>
          <header><h2><StatusIcon tone={key} size={16}/>{txt}<small>{column.length}</small></h2>
            {!readOnly&&!["done","cancelled"].includes(key)&&<button className="icon-button" title={`新建${txt}工作`} aria-label={`新建${txt}工作`} onClick={()=>go(`works/new/status/${key}`)}><Plus size={16}/></button>}
          </header>
          {column.map(w=><BoardCard key={w.id} work={w} readOnly={readOnly} name={name(w.assignee_id)}
            avatar={choices.find(c=>c.id===w.assignee_id)?.avatar} go={go}/>)}
          {!column.length&&<div className="empty-lane">暂无工作</div>}
        </section>;
      })}</div>:!rows.length?
        <Empty kind="works" title={hasFilters?"没有匹配的工作":"暂无 Work"} detail={hasFilters?"请尝试其他搜索词或清除筛选。":"创建工作，选择 Agent 或 Team 负责推进。"}/>:
        <div className="work-table">
          <div className="work-table-head">
            <span>{sortHeading("identifier","工作")}</span><span>状态</span><span>负责人</span>
            <span>{sortHeading("priority","优先级")}</span><span>{sortHeading("updated_at","更新时间")}</span>
          </div>
          {rows.map(w=><button className="work-table-row" onClick={()=>go(`works/${w.id}`)} key={w.id}>
            <span className="work-title"><small>{w.identifier}<WorkMarks work={w}/></small>
              <strong title={w.title}>{w.title}</strong>{w.archived&&<Archive aria-label="已归档" size={14}/>}
            </span>
            <span><Badge tone={w.status}>{states[w.status]}</Badge></span>
            <Assignee name={name(w.assignee_id)} kind={w.assignee_type} refUrl={choices.find(c=>c.id===w.assignee_id)?.avatar}/>
            <Priority value={w.priority}/>
            <time dateTime={w.updated_at}>{date(w.updated_at)}</time>
            <ChevronRight className="row-chevron" size={15}/>
          </button>)}
        </div>}
  </>;
}
function WorkMarks({work:w}:{work:Work}){
  return <>
    {w.webhook&&<Webhook size={13} className="hook-mark" aria-label="Webhook"/>}
    {w.schedule&&<span title={"定时派发 · "+w.schedule.name}><CalendarClock size={14} className="hook-mark" aria-label="定时派发"/></span>}
    {w.follow_up&&<span title={w.follow_up.name+" · "+scheduleTime(w.follow_up.next_fire_at,w.follow_up.timezone)}>
      <Repeat size={14} className="follow-mark" aria-label="有跟进"/>
    </span>}
  </>;
}

const willDispatch=(p:Preview)=>p.targets.some(t=>t.outcome==="enqueued"||t.outcome==="unavailable");
const needsConsent=(p:Preview)=>willDispatch(p)||!!p.follow_ups?.length;
const ending=(status:Status)=>status==="done"||status==="cancelled";

function BoardCard({work:w,name,avatar,go,readOnly}:{work:Work;name:string;avatar?:string;go:Go;readOnly:boolean}){
  const {save,error,pending,setError}=useSave();
  const [moving,setMoving]=useState<{status:Status;preview:Preview}>();
  const update=async(status:Status,preview?:Preview,skip=false)=>{
    if(await save(`/works/${w.id}`,"PUT",{status,expected_revision:w.revision,suppress_run:skip,preview_revision:skip?undefined:preview?.preview_revision}))setMoving(undefined);
  };
  return <article className="board-card">
    <button className="text-button board-link" onClick={()=>go(`works/${w.id}`)}>
      <span className="row-line"><Priority value={w.priority} compact/><small>{w.identifier}</small><WorkMarks work={w}/>{w.archived&&<Archive aria-label="已归档" size={13}/>}</span>
      <strong>{w.title}</strong>
      <Assignee name={name} kind={w.assignee_type} refUrl={avatar}/>
    </button>
    {!readOnly&&!w.archived&&<div className="board-status">
      <StatusIcon tone={moving?.status??w.status}/>
      <select aria-label={`更改 ${w.identifier} 的状态`} disabled={pending} value={moving?.status??w.status} onChange={async e=>{
      const status=e.target.value as Status;
      try{
        const preview=await api<Preview>("/works/preview-trigger","POST",{work_id:w.id,status});
        if(needsConsent(preview))setMoving({status,preview});
        else await update(status,preview);
      }catch(e){setError((e as Error).message);}
    }}>{stateOptions.map(([key,label])=><option key={key} value={key}>{label}</option>)}</select></div>}
    {moving&&<><PreviewTargets preview={moving.preview}/><FollowUpImpact items={moving.preview.follow_ups} ending={ending(moving.status)}/><div className="actions">
      <button disabled={pending||moving.preview.targets.some(t=>t.outcome==="unavailable")} className="primary" onClick={()=>void update(moving.status,moving.preview)}>{willDispatch(moving.preview)?"修改并派发":"确认修改"}</button>
      {willDispatch(moving.preview)&&<button disabled={pending} onClick={()=>void update(moving.status,undefined,true)}>暂不启动</button>}
      <button onClick={()=>setMoving(undefined)}>取消</button>
    </div></>}
    <Banner text={error}/>
  </article>;
}
function WorkEditor({initial,preselected,parent,defaultStatus,choices,go,access}:{access?:ScheduleAccess;initial?:Work;preselected?:Choice;parent?:string;defaultStatus?:Status;choices:Choice[];go:Go}){
  const [draft,setDraft]=useState<Partial<WorkValues>>({});
  const [inherit,setInherit]=useState(!!parent);
  const [dispatch,setDispatch]=useState<"now"|"once"|"cron">("now");
  const work:WorkValues={
    title:initial?.title??"",description:initial?.description??"",acceptance_criteria:initial?.acceptance_criteria??"",
    status:initial?.status??defaultStatus??"todo",priority:initial?.priority??"none",assignee_id:initial?.assignee_id??preselected?.id??"",
    assignee_type:initial?.assignee_type??preselected?.type??"",inputs:initial?.inputs??[],
    environment_ref:initial?.environment_ref,directory:initial?.directory,...draft,
  };
  const set=(v:Partial<WorkValues>)=>setDraft(d=>({...d,...v}));
  const {save,error,pending,setError}=useSave();
  const [preview,setPreview]=useState<Preview>();
  const [busy,setBusy]=useState(false);
  const [suppress,setSuppress]=useState(false);
  const generation=useRef(0);
  const change=(v:Partial<WorkValues>)=>{generation.current++;set(v);setPreview(undefined);};
  function write(suppressed:boolean){return {...work,environment_ref:inherit?undefined:work.environment_ref,directory:inherit?undefined:work.directory,
    work_id:initial?.id,parent_work_id:parent,expected_revision:initial?.revision,suppress_run:suppressed};}
  async function check(){
    const version=generation.current;
    setBusy(true);setError("");
    try{
      const preview=await api<Preview>("/works/preview-trigger","POST",write(suppress));
      if(version===generation.current)setPreview(preview);
    }
    catch(e){setError((e as Error).message);}
    finally{setBusy(false);}
  }
  async function commit(noStart:boolean){
    const v=await save<{entity:Work}>(initial?`/works/${initial.id}`:"/works",initial?"PUT":"POST",
      {...write(noStart),preview_revision:noStart&&!suppress?undefined:preview?.preview_revision});
    if(v)go(`works/${v.entity.id}`);else setPreview(undefined);
  }
  if(dispatch!=="now"){
    if(!access?.can_manage)return <Banner text="定时任务管理权限已变化，请重新登录。"/>;
    return <ScheduleEditor go={go} back="works" enabled={access.enabled} choices={choices}
      newWork={{kind:dispatch,work,change,now:()=>setDispatch("now")}}/>;
  }
  return <>
    <Back onClick={()=>go(initial?`works/${initial.id}`:parent?`works/${parent}`:"works")}>Works</Back>
    <Header title={initial?"编辑 Work":parent?"新建子 Work":"新建 Work"}/>
    <Banner text={error}/>
    {!initial&&!parent&&access?.can_manage&&<TimingTabs value="now" immediate={()=>{}} change={k=>{change({});setDispatch(k);}}/>}
    {!initial&&!parent&&access&&!access.can_manage&&<p className="notice">当前账号不能管理定时任务。</p>}
    <form className="split" onSubmit={e=>{e.preventDefault();void check();}}>
      <div className="stack"><WorkContent work={work} change={change}/></div>
      <aside className="stack">
        <Section title="分配">
          <Assignment {...{work,change,choices,initial,parent,inherit,setInherit}}/>
          <label className="inline"><input type="checkbox" checked={suppress} onChange={e=>{setSuppress(e.target.checked);change({});}}/> 本次暂不启动</label>
          {!preview&&<div className="actions"><button className="primary" disabled={busy||pending||!work.title.trim()}>{busy?"检查中…":"预览并确认"}</button></div>}
          <PreviewTargets preview={preview}/>
          <FollowUpImpact items={preview?.follow_ups} ending={ending(work.status)}/>
          {preview&&<div className="actions">
            {!preview.targets.some(t=>t.outcome==="unavailable")&&<button className="primary" type="button" disabled={pending} onClick={()=>void commit(suppress)}>{preview.targets.some(t=>t.outcome==="enqueued")?"保存并派发":"确认保存"}</button>}
            {!suppress&&preview.targets.some(t=>t.outcome==="enqueued"||t.outcome==="unavailable")&&<button type="button" disabled={pending} onClick={()=>void commit(true)}>仅保存</button>}
          </div>}
        </Section>
      </aside>
    </form>
  </>;
}
const activityNames:Record<string,string>={work_updated:"状态更新",assignment:"分配",child_created:"新建子工作",artifact:"交付",cancel_executions:"停止执行",execution_resolved:"核实终态",action:"队长决策",no_action:"保持现状",failed:"处理失败",webhook:"Webhook 投递",scheduled:"定时派发",follow_up_scheduled:"预约跟进",scheduled_follow_up:"定时跟进",follow_up_withdrawn:"撤回跟进"};
function ReferenceItem({value:r}:{value:Reference}){
  const url=r.kind==="link"&&/^https?:\/\//.test(r.content_or_ref);
  return <div className="item artifact"><Badge tone="artifact-kind">{referenceNames[r.kind]??r.kind}</Badge> <strong>{r.name}</strong><p className="pre">{url?<a href={r.content_or_ref} target="_blank" rel="noreferrer">{r.content_or_ref}</a>:r.content_or_ref}</p></div>;
}

function WorkDetail({work:w,choices,name,go,focusRun}:{focusRun?:string;work:Work;choices:Choice[];name:(id:string)=>string;go:Go}){
  const {readOnly}=useAccess();
  const writable=!readOnly&&!w.archived;
  const children=usePage<Work>(`/works/${w.id}/children`);
  const comments=usePage<Comment>(`/works/${w.id}/comments`);
  const activity=usePage<Activity>(`/works/${w.id}/timeline`);
  const runs=usePage<Run>(`/works/${w.id}/runs?subtree=true`);
  const artifacts=usePage<Artifact>(`/works/${w.id}/artifacts`);
  const binding=useData<Binding>(`/works/${w.id}/execution-binding`,!!w.owner_binding_id);
  const {save,error,pending,setError}=useSave();
  const [all,setAll]=useFilterState("work.allRuns",!!focusRun);
  const [activityOpen,setActivityOpen]=useFilterState("work.activity",false);
  const [comment,setComment]=useState<DraftComment>(blankComment);
  const [preview,setPreview]=useState<Preview>();
  const [mention,setMention]=useState("");
  const [editing,setEditing]=useState<Comment>();
  const [editContent,setEditContent]=useState("");
  const [artifact,setArtifact]=useState<Reference>();
  const [cancel,setCancel]=useState<{work_ids:string[];runs:Run[];preview_revision:string;follow_ups?:FollowUp[]}>();
  const [scope,setScope]=useState("self");
  const [cancelOpen,setCancelOpen]=useState(false);
  const [statusPreview,setStatusPreview]=useState<{status:Status;preview:Preview}>();
  const [feedback,setFeedback]=useState("");
  const [busy,setBusy]=useState(false);
  const [propertyStatus,setPropertyStatus]=useState<Status>();
  const change=(v:Partial<DraftComment>)=>{setComment(x=>({...x,...v}));setPreview(undefined);};
  const payload=(q:DraftComment)=>({...q,mentions:q.mentions.map(c=>({id:c.id,type:c.type}))});
  async function previewComment(next:DraftComment=comment){
    setBusy(true);setError("");
    try{setPreview(await api<Preview>(`/works/${w.id}/comments/trigger-preview`,"POST",payload(next)));}
    catch(e){setError((e as Error).message);}
    finally{setBusy(false);}
  }
  async function updateStatus(status:Status,suppress_run=false,preview_revision?:string){
    const result=await save(`/works/${w.id}`,"PUT",{status,suppress_run,preview_revision,expected_revision:w.revision});
    if(result){setStatusPreview(undefined);setPropertyStatus(undefined);}
  }
  async function checkStatus(status:Status){
    if(status===w.status)return;
    setPropertyStatus(status);
    try{
      const v=await api<Preview>("/works/preview-trigger","POST",{work_id:w.id,status});
      if(needsConsent(v))setStatusPreview({status,preview:v});
      else await updateStatus(status,false,v.preview_revision);
    }catch(e){setError((e as Error).message);setPropertyStatus(undefined);}
  }
  async function inspectCancel(){
    try{setCancel(await api(`/works/${w.id}/cancel-executions`,"POST",{scope,dry_run:true}));}
    catch(e){setError((e as Error).message);}
  }
  const records=runs.data??[];
  const activeRuns=records.filter(live);
  const recentRuns=records.filter(r=>!live(r));
  const result=w.result_comment_id?comments.data?.find(c=>c.id===w.result_comment_id):undefined;
  return <>
    {w.parent_work_id&&<Back onClick={()=>go(`works/${w.parent_work_id}`)}>父 Work</Back>}
    <Header title={w.title} meta={<>{w.archived&&<Badge>已归档</Badge>}<Badge tone={w.status}>{states[w.status]}</Badge></>}>
      {!w.archived&&<><WriteButton onClick={()=>go(`works/${w.id}/edit`)}><Pencil size={15}/>编辑 Work</WriteButton>
      {w.status==="in_review"&&<WriteButton className="primary" disabled={pending} onClick={()=>void checkStatus("done")}><Check size={16}/>确认完成</WriteButton>}</>}
    </Header>
    <Banner text={error||comments.error?.message||runs.error?.message}/>
    {feedback&&<p className="notice" role="status">{feedback}</p>}
    <div className="split work-detail">
      <div className="stack">
        <Section title="工作目标">
          <p className="pre">{w.description||"暂无详细要求"}</p>
          {w.acceptance_criteria&&<><h3>验收标准</h3><p className="pre">{w.acceptance_criteria}</p></>}
          {w.inputs?.map((r,i)=><ReferenceItem value={r} key={i}/>)}
          {children.data?.length===0&&writable&&<button className="subtle add-child" onClick={()=>go(`works/new/child/${w.id}`)}><Plus size={14}/>添加子 Work</button>}
        </Section>
        <ScheduleSource work={w}/>
        {w.webhook&&<WebhookSource input={w.webhook} teamName={name(w.webhook.team_id)}/>}
        {!!children.data?.length&&<Section title="子 Work" count={children.data.length} action={writable&&<button onClick={()=>go(`works/new/child/${w.id}`)}><Plus size={14}/>添加</button>}>
          {children.data?.map(c=><button className="work-link" onClick={()=>go(`works/${c.id}`)} key={c.id}><small>{c.identifier}</small><span className="grow">{c.title}</span><Badge tone={c.status}>{states[c.status]}</Badge><small>{name(c.assignee_id)} · {records.filter(r=>r.work_id===c.id&&live(r)).length} 项执行</small></button>)}
        </Section>}
        <Section title="结果与产物" className="delivery" action={writable&&<button onClick={()=>setArtifact({kind:"text",name:"",content_or_ref:""})}><Plus size={14}/>添加</button>}>
          {result&&!result.deleted&&<p className="pre">{result.content}</p>}
          {artifacts.data?.map(r=><ReferenceItem key={r.id} value={r}/>)}
          {!result&&!artifacts.data?.length&&!artifact&&<p className="muted">暂无交付结果</p>}
          {writable&&artifact&&<form onSubmit={async e=>{e.preventDefault();if(await save(`/works/${w.id}/artifacts`,"POST",artifact))setArtifact(undefined);}}>
            <ReferenceForm reference={artifact} onChange={setArtifact}/><div className="actions"><button type="button" onClick={()=>setArtifact(undefined)}>取消</button><button className="primary" disabled={pending}>添加产物</button></div>
          </form>}
        </Section>
        <Section title="协作时间线" className="discussion" action={<button onClick={()=>setActivityOpen(!activityOpen)}><History size={14}/>{activityOpen?"隐藏活动":"查看活动"}</button>}>
          {activityOpen&&<div className="activity">{activity.data?.map(a=><div key={a.id}><Badge>{activityNames[a.type]??a.type}</Badge> {a.type==="work_updated"?(states[a.detail as Status]??a.detail):a.detail} <small>{a.actor_name&&a.actor_name+" · "}{date(a.created_at)}</small></div>)}</div>}
          {comments.data?.slice().reverse().map(c=><article key={c.id} className={"comment "+(c.parent_comment_id?"reply":"")}>
            <div className="row-line"><Avatar name={c.author_type==="agent"?name(c.author_id??""):c.author_name||"历史操作者"} kind={c.author_type} refUrl={choices.find(item=>item.id===c.author_id)?.avatar}/>
              <b>{c.author_type==="agent"?name(c.author_id??""):c.author_name||"历史操作者"}</b><small>{date(c.created_at)}</small>{c.comment_type==="note"&&<Badge>备注</Badge>}
            </div>
            {!c.deleted&&!!c.mentions?.length&&<div className="comment-targets">{c.mentions.map((m,i)=>
              <a key={i} href={`#/${m.type==="team"?"teams":"agents"}/${m.id}`}>@{name(m.id)}</a>
            )}</div>}
            {writable&&c.can_edit&&editing?.id===c.id?<form onSubmit={async e=>{e.preventDefault();if(await save(`/comments/${c.id}`,"PUT",{content:editContent,expected_revision:c.revision}))setEditing(undefined);}}>
              <Field label="编辑评论"><textarea value={editContent} onChange={e=>setEditContent(e.target.value)}/></Field>
              <div className="actions"><button type="button" onClick={()=>setEditing(undefined)}>取消</button><button disabled={pending}>保存</button></div>
            </form>:<p className="pre">{c.deleted?"评论已删除":c.content}</p>}
            {!c.deleted&&writable&&<div className="actions">
              <button className="subtle" onClick={()=>change({parent_comment_id:c.id})}><Reply size={14}/>回复</button>
              <button className="subtle" disabled={pending} onClick={()=>void save(`/works/${w.id}`,"PUT",{result_comment_id:c.id,expected_revision:w.revision})}>标记为结果</button>
              {c.can_edit&&<><button className="subtle" onClick={()=>{setEditing(c);setEditContent(c.content);}}>编辑</button><button className="subtle" disabled={pending} onClick={()=>void save(`/comments/${c.id}`,"DELETE",{expected_revision:c.revision})}>删除</button></>}
            </div>}
          </article>)}
          {!comments.data?.length&&!activityOpen&&readOnly&&<p className="muted">暂无评论</p>}
          {writable&&<form className="composer" onSubmit={async e=>{
            e.preventDefault();
            if(!preview){await previewComment();return;}
            const r=await save<{trigger_result:{outcome:string}[]}>(`/works/${w.id}/comments`,"POST",{...payload(comment),preview_revision:preview.preview_revision});
            if(r){setComment(blankComment());setPreview(undefined);setFeedback(r.trigger_result.map(t=>({enqueued:"已入队",coalesced:"已合并",suppressed:"未启动",unavailable:"目标不可用"})[t.outcome]??t.outcome).join(" · "));}
          }}>
            {comment.parent_comment_id&&<p className="muted">回复评论 <button type="button" onClick={()=>change({parent_comment_id:""})}>取消回复</button></p>}
            <Field label="添加评论"><textarea rows={4} value={comment.content} onChange={e=>change({content:e.target.value})} placeholder="补充信息或请 Agent 跟进"/></Field>
            <div className="row-line">
              <select aria-label="添加提及" value={mention} onChange={e=>{
                const value=e.target.value;setMention("");
                const c=choices.find(x=>assigneeKey(x.type,x.id)===value);
                if(c&&!comment.mentions.some(x=>x.id===c.id))change({mentions:[...comment.mentions,c]});
              }}>
                <option value="">＠ 提及 Agent 或 Team</option>{choices.map(c=><option key={c.id} value={assigneeKey(c.type,c.id)}>{c.name} · {c.type}</option>)}
              </select>
              <label className="inline"><input type="checkbox" checked={comment.comment_type==="note"} onChange={e=>change({comment_type:e.target.checked?"note":"comment"})}/> 仅备注</label>
            </div>
            {comment.mentions.length>0&&<div className="actions">{comment.mentions.map(c=><button type="button" key={c.id} onClick={()=>change({mentions:comment.mentions.filter(x=>x.id!==c.id)})}>@{c.name} ×</button>)}</div>}
            <PreviewTargets preview={preview} selected={comment.selected_target_contexts} suppress={comment.suppress_agent_ids}
              onSelect={(id,context)=>{const next={...comment,selected_target_contexts:{...comment.selected_target_contexts,[id]:context}};setComment(next);void previewComment(next);}}
              onSuppress={value=>{const next={...comment,suppress_agent_ids:value};setComment(next);void previewComment(next);}}/>
            {activeRuns.length>0&&<p className="muted">同一讨论中的新请求将在当前执行结束后处理。</p>}
            <div className="actions"><button className="primary" disabled={pending||busy||!comment.content.trim()||!!preview?.targets.some(t=>t.outcome==="needs_context")}><Send size={14}/>{preview?"发送评论":"预览评论触发"}</button></div>
          </form>}
        </Section>
      </div>
      <aside className="stack">
        <Section title="属性" className="properties">
          <label className="property"><span>状态</span><span className="status-picker">
            <StatusIcon tone={propertyStatus??w.status}/><select title={readOnly?developerRequired:undefined} disabled={pending||!writable} value={propertyStatus??w.status} onChange={e=>void checkStatus(e.target.value as Status)}>{stateOptions.map(([key,label])=><option key={key} value={key}>{label}</option>)}</select></span></label>
          {writable&&statusPreview&&<><PreviewTargets preview={statusPreview.preview}/><FollowUpImpact items={statusPreview.preview.follow_ups} ending={ending(statusPreview.status)}/><div className="actions">
            <button className="primary" disabled={statusPreview.preview.targets.some(t=>t.outcome==="unavailable")} onClick={()=>void updateStatus(statusPreview.status,false,statusPreview.preview.preview_revision)}>{willDispatch(statusPreview.preview)?"修改并派发":"确认修改"}</button>
            {willDispatch(statusPreview.preview)&&<button onClick={()=>void updateStatus(statusPreview.status,true)}>暂不启动</button>}
            <button onClick={()=>{setStatusPreview(undefined);setPropertyStatus(undefined);}}>取消</button>
          </div></>}
          <div className="property"><span>负责人</span><Assignee name={name(w.assignee_id)} kind={w.assignee_type} refUrl={choices.find(c=>c.id===w.assignee_id)?.avatar}/></div>
          {(w.environment_ref||w.directory||records.some(r=>r.protocol===2))&&<div className="property"><span>执行环境</span><span>{w.environment_ref||"跟随 Agent"}{w.directory&&" · "+w.directory}</span></div>}
          <div className="property"><span>优先级</span><Priority value={w.priority}/></div>
          <Authors value={w}/>
          <div className="property"><span>更新时间</span><time dateTime={w.updated_at}>{date(w.updated_at)}</time></div>
          {binding.data?.versions&&<details><summary>执行版本</summary>{Object.entries(binding.data.versions).map(([aid,version])=>{
            const number=binding.data?.version_numbers?.[aid];
            return <p key={aid}><a href={`#/agents/${aid}`+(number?"/v"+number:"")}>{name(aid)} · {number?"v"+number:version.slice(0,8)}</a></p>;
          })}</details>}
          {writable&&<div className="actions">
            {w.assignee_id&&<Redispatch workID={w.id} label="启动当前负责人" followUp={!w.owner_binding_id?w.follow_up:undefined}/>}
            <button disabled={pending} onClick={()=>setCancelOpen(!cancelOpen)}><Square size={12}/>停止相关执行</button>
          </div>}
          {writable&&cancelOpen&&<div className="notice">
            <Field label="影响范围"><select value={scope} onChange={e=>{setScope(e.target.value);setCancel(undefined);}}><option value="self">本 Work</option><option value="subtree">本 Work 与子 Work</option></select></Field>
            <button disabled={pending} onClick={()=>void inspectCancel()}>预览停止范围</button>
            {cancel&&<><p>{cancel.work_ids.length} 项 Work，{cancel.runs.length} 次活跃执行</p><FollowUpImpact items={cancel.follow_ups} stopping/><div className="actions">
              <button className="danger" disabled={pending} onClick={async()=>{if(await save(`/works/${w.id}/cancel-executions`,"POST",{scope,set_work_cancelled:true,expected_revision:w.revision,preview_revision:cancel.preview_revision})){setCancelOpen(false);setCancel(undefined);}}}>取消工作并停止执行</button>
              <button disabled={pending} onClick={async()=>{if(await save(`/works/${w.id}/cancel-executions`,"POST",{scope,expected_revision:w.revision,preview_revision:cancel.preview_revision})){setCancelOpen(false);setCancel(undefined);}}}>仅停止</button>
            </div></>}
          </div>}
          {!readOnly&&<button className="subtle archive-action" disabled={pending} onClick={()=>{
            if(!w.archived&&(w.schedule||w.follow_up)){
              const warning=[w.follow_up&&"归档会终止跟进「"+w.follow_up.name+"」。",w.schedule&&"归档不改变来源计划。严格模式下未关闭的工作仍会拦截新一期。"].filter(Boolean).join("");
              if(!window.confirm(warning+"确认归档？"))return;
            }
            void save(`/works/${w.id}/${w.archived?"restore":"archive"}`,"POST",{expected_revision:w.revision});
          }}><Archive size={14}/>{w.archived?"恢复":"归档"}</button>}
        </Section>
        <FollowUpPanel work={w} go={go}/>
        <Section title="执行日志" className="execution-log" count={records.length} action={recentRuns.length>3&&<button onClick={()=>setAll(!all)}>{all?"收起":"查看全部"}</button>}>
          {[...activeRuns,...(all?recentRuns:recentRuns.slice(0,3))].map(r=><RunRow key={r.id} run={r} focus={r.id===focusRun}/>)}
          {!records.length&&<p className="muted">尚无执行</p>}
        </Section>
      </aside>
    </div>
  </>;
}
