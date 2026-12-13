"use client";
import { RunRow } from "./run";
import {
  Archive, BookOpen, Brain, CircleCheck, CloudUpload, Cpu, Eye,
  Maximize2, MessagesSquare, Monitor, Pencil, Play, Plug, Plus, Save, Send, Sparkles, Tag,
} from "lucide-react";
import { ArchiveFilter, Authors, Back, FilterSelect, ReadOnlyNotice, SearchBox, WriteButton } from "./components";
import { AgentInspector } from "./agent-inspector";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Agent, api, canUseChatGPT, date, Debug, Draft, emptySpec, Engine, engineName, query, Resource, ResourceBinding, Run, Spec, Team, useAccess, useData, useFilterState, useOperator, usePage, Version } from "./data";
import { Avatar, Badge, Banner, Empty, Field, Go, Header, Section, Spin, useSave } from "./components";

import {available, BindingSelect, codexModel, EngineSelect, EnvironmentSelect, ResourceGuidance, ResourceSelect} from "./resources";

const release:Record<string,string>={unpublished:"未发布",published:"已发布",has_draft:"有未发布修改",archived:"已归档"};
const moduleLabels={skills:"Skills",mcp:"MCP 服务",knowledge:"知识来源"} as const;

export function Agents({id,mode,go}:{id?:string;mode?:string;go:Go}){
  const {readOnly}=useAccess();
  const [search,setSearch]=useFilterState("agents.search","");
  const [showArchived,setShowArchived]=useFilterState("agents.archived",false);
  const [filter,setFilter]=useFilterState("agents.release","");
  const list=usePage<Agent>("/agents?"+query({q:search,archived:showArchived?"true":undefined,status:filter}));
  const agent=useData<Agent>(`/agents/${id}`,!!id&&id!=="new");
  if(id==="new")return readOnly?<ReadOnlyNotice back="agents" label="Agent 列表"/>:<AgentEditor key="new" go={go}/>;
  if(id){
    if(agent.isPending)return <Spin/>;
    if(!agent.data)return <Banner text={agent.error?.message}/>;
    if(mode==="edit"&&!readOnly&&!agent.data.archived)return <AgentEditor key={id} id={id} go={go}/>;
    if(mode==="edit"||mode==="draft"||/^v\d+$/.test(mode??"")){
      return <AgentInspector key={id+mode} agent={agent.data} version={mode?.startsWith("v")?mode:"draft"} go={go}/>;
    }
    return <AgentDetail key={id} agent={agent.data} go={go}/>;
  }
  return <>
    <Header title="Agents" count={list.data?.length}><WriteButton className="primary" onClick={()=>go("agents/new")}><Plus size={16}/>新建 Agent</WriteButton></Header>
    <div className="toolbar"><SearchBox label="搜索 Agent" value={search} onChange={setSearch}/>
      <FilterSelect label="发布状态" value={filter} icon={CircleCheck} onChange={v=>{setFilter(v);if(v==="archived")setShowArchived(true);}}>
        <option value="">全部发布状态</option>{Object.entries(release).map(([key,text])=><option value={key} key={key}>{text}</option>)}
      </FilterSelect>
      <ArchiveFilter checked={showArchived} onChange={v=>{setShowArchived(v);if(!v&&filter==="archived")setFilter("");}}/>
    </div>
    <Banner text={list.error?.message}/>
    {list.isPending?<Spin/>:!list.data?.length?<Empty kind="agents" title={search||filter?"没有匹配的 Agent":"暂无 Agent"} detail={search||filter?"请尝试其他搜索词或筛选条件。":"新建 Agent，配置职责和运行环境。"}/>:
      <div className="cards">{list.data.map(a=><button className="card" key={a.id} onClick={()=>go(`agents/${a.id}`)}>
        <div className="row-line card-title"><Avatar name={a.identity.name} refUrl={a.identity.avatar_ref}/><h2 className="grow">{a.identity.name}</h2><Badge tone={a.release_status}>{release[a.release_status]}</Badge></div>
        <p>{a.identity.description||"尚未填写职责"}</p>
        {!!a.identity.tags?.filter(Boolean).length&&<div className="tags">{a.identity.tags.filter(Boolean).map((t,i)=><Badge key={i}>{t}</Badge>)}</div>}
        <div className="row-line card-footer"><Tag size={14}/>{a.version_no?`v${a.version_no}`:"草稿"}<span className="grow"/>
          {!a.archived&&<span className={a.active_runs?"presence busy":"presence"}>{a.active_runs?`${a.active_runs} 项执行`:"空闲"}</span>}
        </div>
      </button>)}</div>}
  </>;
}

function AgentDetail({agent:a,go}:{agent:Agent;go:Go}){
  const {readOnly,operator}=useAccess();
  const versions=usePage<Version>(`/agents/${a.id}/versions`);
  const runs=usePage<Run>(`/agents/${a.id}/runs`);
  const teams=usePage<Team>("/teams");
  const selectedTeams=teams.data?.filter(t=>t.members.some(m=>m.agent_id===a.id))??[];
  const {save,error,pending}=useSave();
  return <>
    <Back onClick={()=>go("agents")}>Agents</Back>
    <Header title={a.identity.name} description={a.identity.description} avatar={<Avatar name={a.identity.name} refUrl={a.identity.avatar_ref}/>}>
      <Badge tone={a.release_status}>{release[a.release_status]}{a.version_no?` · v${a.version_no}`:""}</Badge>
      <button onClick={()=>go(`agents/${a.id}/draft`)}><Eye size={15}/>查看配置</button>
      {!a.archived&&!readOnly&&<button onClick={()=>go(`agents/${a.id}/edit`)}><Pencil size={15}/>编辑配置</button>}
      {a.published_version_id&&!a.archived&&<WriteButton className="primary" onClick={()=>go(`works/new/agent/${a.id}`)}><Plus size={16}/>派发工作</WriteButton>}
      {!readOnly&&<button disabled={pending} onClick={()=>void save(`/agents/${a.id}/${a.archived?"restore":"archive"}`,"POST",{expected_revision:a.revision})}><Archive size={14}/>{a.archived?"恢复":"归档"}</button>}
    </Header>
    <Banner text={error||versions.error?.message||runs.error?.message}/>
    <div className="split"><div className="stack">
      <Section title="执行记录" count={runs.data?.length}>{runs.data?.length ? runs.data.map(r=><RunRow run={r} key={r.id}/>):<Empty title="暂无正式执行"/>}</Section>
      <Section title="发布版本" count={versions.data?.length}>{versions.data?.length ? versions.data.map(v=><details key={v.id}>
        <summary>v{v.version_no} · {date(v.published_at)}{v.published_by&&" · "+v.published_by}{v.id===a.published_version_id?" · 当前发布":""}</summary>
        <p className="pre">{v.spec.instructions||"未填写 Prompt"}</p>
        <div className="row-line">
          {(operator?.protocol===2||v.spec.execution.engine==="codex")&&<Badge>{engineName(v.spec.execution.engine)}</Badge>}
          <Badge>{v.spec.model.ref||"默认模型"}</Badge><Badge>{v.spec.execution.target||"默认环境"}</Badge>
        </div>
        <div className="actions agent-version-actions">
        <a href={`#/agents/${a.id}/v${v.version_no}`}>查看与比较版本</a>
        {!a.archived&&!readOnly&&<button disabled={pending} onClick={async()=>{
          try{
            const d=await api<Draft>(`/agents/${a.id}/draft`);
            if(d.based_on_version_id===v.id||window.confirm("将此版本复制到当前草稿？")){
              if(await save(`/agents/${a.id}/draft/from-version`,"POST",{version_id:v.id,expected_revision:d.revision}))go(`agents/${a.id}/edit`);
            }
          }catch(e){window.alert((e as Error).message);}
        }}>复制为草稿</button>}
        </div>
      </details>):<Empty title="尚未发布"/>}</Section>
    </div><aside className="stack">
      <Section title="能力与状态">
        <Authors value={a}/>
        <div className="property"><span>当前执行</span><span className={a.active_runs?"presence busy":"presence"}>{a.active_runs?`${a.active_runs} 项执行`:"空闲"}</span></div>
        {versions.data?.[0]&&<>
          {(operator?.protocol===2||versions.data[0].spec.execution.engine==="codex")&&<div className="property"><span>执行引擎</span><span>{engineName(versions.data[0].spec.execution.engine)}</span></div>}
          <div className="property"><span>模型</span><span>{versions.data[0].spec.model.ref||"默认"}</span></div>
          <div className="property"><span>执行环境</span><span>{versions.data[0].spec.execution.target||"默认"}</span></div>
          <div className="property"><span>Skills</span><span>{versions.data[0].spec.skills?.length??0}</span></div>
          <div className="property"><span>MCP 服务</span><span>{versions.data[0].spec.mcp?.length??0}</span></div>
        </>}
      </Section>
      <Section title="所属 Team">{selectedTeams.map(t=><button className="text-button member-link" key={t.id} onClick={()=>go(`teams/${t.id}`)}><Avatar name={t.name} kind="team" refUrl={t.avatar_ref} small/>{t.name}</button>)}{!selectedTeams.length&&<p className="muted">暂无 Team</p>}</Section>
    </aside></div>
  </>;
}

function AgentEditor({id,go}:{id?:string;go:Go}){
  const data=useData<Draft>(`/agents/${id}/draft`,!!id);
  const versions=usePage<Version>(`/agents/${id}/versions`,!!id);
  const resources=usePage<Resource>("/agent-resources");
  const operator=useOperator().data;
  const legacy=operator?.protocol===1;
  const profiles=resources.data?.filter(r=>r.kind==="profile")??[];
  const defaultProfile=profiles.find(r=>r.default);
  const {save,pending,error}=useSave();
  const [local,setLocal]=useState<Spec|null>(null);
  const [full,setFull]=useState(false);
  const [confirm,setConfirm]=useState(false);
  const dshProfile=useRef<string|undefined>(undefined);
  const original=data.data?.spec;
  const spec=local??original??emptySpec();
  const codex=spec.execution.engine==="codex";
  const personal=canUseChatGPT(operator);
  const choices=resources.data?.filter(r=>r.kind==="model"&&(r.auth_mode!=="chatgpt"||personal))??[];
  const models=codex?choices.map(codexModel):choices.map(m=>m.auth_mode==="chatgpt"?{...m,status:"codex_only"}:m);
  const selectedModel=models.find(m=>spec.model.ref?m.ref===spec.model.ref&&(!spec.model.version||m.version===spec.model.version):m.default);
  const unavailable=selectedModel?.status==="codex_only"||codex&&(legacy||!operator?.codex_enabled);
  const blocked=unavailable||codex&&!!resources.data&&(!selectedModel||!available(selectedModel));
  const dirty=local!==null&&JSON.stringify(local)!==JSON.stringify(original);
  const update=(part:Partial<Spec>)=>setLocal({...spec,...part});
  function changeEngine(engine:Engine){
    if(engine==="codex")dshProfile.current=spec.execution.profile;
    update({execution:{...spec.execution,
      engine:engine==="dsh"&&(!original?.execution.engine||legacy)?undefined:engine,
      profile:engine==="codex"?undefined:dshProfile.current,
    }});
  }
  const published=versions.data?.[0]?.spec;
  const diffs=(Object.keys(spec) as (keyof Spec)[]).filter(k=>JSON.stringify(spec[k])!==JSON.stringify(published?.[k]));
  useEffect(()=>{
    const warn=(e:BeforeUnloadEvent)=>{if(dirty){e.preventDefault();e.returnValue="";}};
    const navigate=(e:MouseEvent)=>{
      if(dirty && e.target instanceof Element && e.target.closest('a[href^="#/"]') && !window.confirm("放弃未保存的修改？"))e.preventDefault();
    };
    window.addEventListener("beforeunload",warn);
    document.addEventListener("click",navigate,true);
    return()=>{window.removeEventListener("beforeunload",warn);document.removeEventListener("click",navigate,true);};
  },[dirty]);
  const leave=()=>{if(!dirty||window.confirm("放弃未保存的修改？"))go(id?`agents/${id}`:"agents");};
  async function saveDraft():Promise<{id:string;revision:number}|undefined>{
    if(!id){
      const a=await save<Agent>("/agents","POST",{spec});
      if(!a)return;
      return {id:a.id,revision:1};
    }
    if(!dirty&&data.data)return {id,revision:data.data.revision};
    const d=await save<Draft>(`/agents/${id}/draft`,"PUT",{spec,expected_revision:data.data?.revision});
    if(d){dshProfile.current=undefined;setLocal(null);return {id,revision:d.revision};}
  }
  async function commit(publish:boolean){
    const d=await saveDraft();
    if(!d)return;
    if(publish){
      if(await save<Version>(`/agents/${d.id}/publish`,"POST",{expected_draft_revision:d.revision})){
        setConfirm(false);go(`agents/${d.id}`);
      } else if(!id){go(`agents/${d.id}/edit`);}
    } else if(!id){go(`agents/${d.id}/edit`);}
  }
  if(id&&data.isPending)return <Spin/>;
  if(id&&data.error)return <Banner text={data.error.message}/>;
  return <>
    <Back onClick={leave}>{id?"Agent 详情":"Agents"}</Back>
    <Header title={id?"Agent 开发":"新建 Agent"} description={id?spec.identity.name:"配置职责、能力和测试环境"}>
      <Badge tone={dirty?"has_draft":"unpublished"}>{dirty?"有未保存修改":id?`草稿 r${data.data?.revision}`:"新草稿"}</Badge>
      <button disabled={pending||unavailable||!spec.identity.name.trim()} onClick={()=>void commit(false)}><Save size={15}/>保存草稿</button>
      <button className="primary" disabled={pending||blocked||!spec.identity.name.trim()} onClick={()=>setConfirm(true)}><CloudUpload size={16}/>发布更新</button>
    </Header>
    <Banner text={error||resources.error?.message}/>
    {confirm&&<div className="notice"><b>发布配置</b><p>变更模块：{diffs.join("、")||"无配置变更"}</p><div className="actions"><button onClick={()=>setConfirm(false)}>返回</button><button className="primary" disabled={pending||blocked} onClick={()=>void commit(true)}>确认发布</button></div></div>}
    <div className="editor">
      <Section title="身份与 Prompt" action={<button onClick={()=>setFull(!full)}><Maximize2 size={14}/>{full?"关闭全屏":"全屏编辑"}</button>}>
        <Field label="名称"><input value={spec.identity.name} onChange={e=>update({identity:{...spec.identity,name:e.target.value}})}/></Field>
        <Field label="职责描述"><textarea rows={2} value={spec.identity.description} onChange={e=>update({identity:{...spec.identity,description:e.target.value}})}/></Field>
        <div className="avatar-input"><Avatar name={spec.identity.name} refUrl={spec.identity.avatar_ref}/>
        <Field label="头像 URL"><input placeholder="https://" value={spec.identity.avatar_ref??""} onChange={e=>update({identity:{...spec.identity,avatar_ref:e.target.value}})}/></Field></div>
        <Field label="标签（逗号分隔）"><input placeholder="如 调研,文档" value={spec.identity.tags?.join(",")??""} onChange={e=>update({identity:{...spec.identity,tags:e.target.value.split(",")}})}/></Field>
        <div className={full?"prompt-full":""}>{full&&<button onClick={()=>setFull(false)}>完成编辑</button>}
          <Field label="Prompt · Markdown"><textarea placeholder="描述 Agent 的职责、工作方式和交付要求" className="prompt" rows={13} value={spec.instructions} onChange={e=>update({instructions:e.target.value})}/></Field>
        </div>
      </Section>
      <Section title="能力配置" className="capabilities">
        <details open><summary><Cpu className="cap-icon model" size={16}/>模型设置<span>{spec.model.ref||"默认"}</span></summary>
          {legacy&&codex&&<div className="notice">
            <p>此草稿使用 Codex，当前 v1 启动器仅支持 DSH。切换后请核对模型和运行配置。</p>
            <button type="button" onClick={()=>changeEngine("dsh")}>改用 DSH</button>
          </div>}
          {operator?.protocol===2&&<Field label="执行引擎">
            <EngineSelect label="执行引擎" value={spec.execution.engine} enabled={!!operator.codex_enabled} change={changeEngine}/>
            {!operator.codex_enabled?<small className={codex?"danger":""}>Codex 尚未配置，{codex?"请改用 DSH 或联系部署管理员。":"请联系部署管理员。"}</small>:
              codex&&<small>{selectedModel?.auth_mode==="chatgpt"?"ChatGPT Login 使用个人订阅额度，只有你可以发起执行。":
                personal?"可选择个人 ChatGPT 订阅，或通过 API Key 连接支持 Responses API 的服务。":
                "请选择支持 Responses API 的自定义模型服务，使用部署环境或 Frigate 管理的密钥。"}</small>}
          </Field>}
          <BindingSelect label="模型" empty="系统默认" resources={models} binding={spec.model} showDefault legacy={legacy} change={model=>update({model})}/>
          {codex&&!unavailable&&resources.data&&!spec.model.ref&&!selectedModel&&<p className="danger">系统未指定默认模型，请选择支持 Codex 的模型。</p>}
          {legacy&&<Options label="模型参数" binding={spec.model} change={model=>update({model})}/>}
          {resources.data&&!models.some(available)&&<ResourceGuidance kind="models"/>}
        </details>
        {Object.entries(moduleLabels).map(([key,label])=>{
          const k=key as keyof typeof moduleLabels;
          return <Bindings key={key} legacy={legacy} label={label} values={spec[k]??[]} change={values=>update({[k]:values})} resources={resources.data?.filter(r=>r.kind===k||k==="skills"&&r.kind==="skill")??[]}/>;
        })}
        <details open><summary><Monitor className="cap-icon environment" size={16}/>执行环境<span>{spec.execution.target||"默认"}</span></summary>
          {!codex&&<ResourceSelect label="运行配置（Profile）" empty={defaultProfile?"默认 · "+defaultProfile.name:"系统默认"} legacy={legacy}
            resources={profiles} value={spec.execution.profile??""} change={profile=>update({execution:{...spec.execution,profile}})}/>}
          <EnvironmentSelect resources={resources.data??[]} legacy={legacy} target={spec.execution.target} directory={spec.execution.directory}
            change={(target,directory)=>update({execution:{...spec.execution,target,directory}})} empty="系统默认"/>
          {resources.data&&!resources.data.some(r=>r.kind==="execution"&&available(r))&&<ResourceGuidance kind="environments"/>}
          <div className="two"><Field label="并发上限"><input type="number" min="1" max="20" value={spec.execution.concurrency??""} placeholder="1" onChange={e=>update({execution:{...spec.execution,concurrency:Number(e.target.value)||undefined}})}/></Field>
          <Field label="超时（秒）"><input type="number" min="1" value={spec.execution.timeout_seconds??""} placeholder="1800" onChange={e=>update({execution:{...spec.execution,timeout_seconds:Number(e.target.value)||undefined}})}/></Field></div>
        </details>
        <details><summary><Brain className="cap-icon memory" size={16}/>长期记忆<span>{spec.memory.ref||"关闭"}</span></summary>
          <BindingSelect label="记忆来源" empty="关闭" resources={resources.data?.filter(r=>r.kind==="memory")??[]}
            binding={spec.memory} legacy={legacy} change={memory=>update({memory})}/>
          {legacy&&<Options label="读写策略" binding={spec.memory} change={memory=>update({memory})}/>}
        </details>
      </Section>
      <DebugPanel key={id??"new"} agentId={id} revision={data.data?.revision} dirty={dirty} blocked={blocked} saveDraft={saveDraft}/>
    </div>
  </>;
}

function Options({label,binding,change}:{label:string;binding:ResourceBinding;change:(b:ResourceBinding)=>void}){
  const [local,setLocal]=useState<string>();
  const [error,setError]=useState("");
  return <Field label={label+"（JSON 对象）"}><textarea rows={2} value={local??(binding.options?JSON.stringify(binding.options):"")} onChange={e=>{
    const text=e.target.value;setLocal(text);
    try{
      const value=text.trim()?JSON.parse(text):undefined;
      if(value&&(typeof value!=="object"||Array.isArray(value)))throw new Error();
      change({...binding,options:value});setError("");
    }catch{setError("请输入 JSON 对象");}
  }}/>{error&&<small className="danger">{error}</small>}</Field>;
}
function Bindings({label,values,change,resources,legacy}:{legacy:boolean;label:string;values:ResourceBinding[];change:(items:ResourceBinding[])=>void;resources:Resource[]}){
  const set=(i:number,b:ResourceBinding)=>change(values.map((v,j)=>i===j?b:v));
  const Icon=label==="Skills"?Sparkles:label==="MCP 服务"?Plug:BookOpen;
  return <details><summary><Icon className={`cap-icon ${label==="Skills"?"skills":label==="MCP 服务"?"mcp":"knowledge"}`} size={16}/>{label}<span>{values.length} 项</span></summary>
    {values.map((b,i)=><div className="resource" key={i}>
      <BindingSelect label="资源引用" empty="选择已授权的资源" legacy={legacy} resources={resources} binding={b} change={value=>set(i,value)}/>
      {legacy&&<>
        <Field label="固定版本"><input value={b.version??""} onChange={e=>set(i,{...b,version:e.target.value})}/></Field>
        <Options label="绑定参数" binding={b} change={v=>set(i,v)}/>
      </>}
      <button onClick={()=>change(values.filter((_,j)=>i!==j))}>移除</button>
    </div>)}
    {!legacy&&!resources.some(available)?<p className="muted">暂无可用资源，请联系管理员。</p>:
      <button className="subtle" onClick={()=>change([...values,{ref:""}])}><Plus size={14}/>添加绑定</button>}
  </details>;
}

function DebugPanel({agentId,revision,dirty,blocked,saveDraft}:{agentId?:string;revision?:number;dirty:boolean;blocked:boolean;saveDraft:()=>Promise<{id:string;revision:number}|undefined>}){
  const {operator}=useAccess();
  const {save,pending,error}=useSave();
  const [selected,setSelected]=useState("");
  const history=usePage<Debug>(`/agents/${agentId}/debug-sessions`,!!agentId);
  const debug=history.data?.find(d=>d.id===selected)??history.data?.[0];
  const plan=debug?.plan_snapshot;
  const engine=plan?.runtime.engine||debug?.spec_snapshot.execution.engine;
  const unavailable=engine==="codex"&&!operator?.codex_enabled;
  const [clearing,setClearing]=useState(false);
  const runs=usePage<Run>(`/debug-sessions/${debug?.id}/runs`,!!debug&&!clearing);
  const [message,setMessage]=useState("");
  const log=useRef<HTMLDivElement>(null);
  const latest=runs.data?.[0];
  const interaction=latest?.interactions?.find(i=>i.status==="pending")?.id;
  useLayoutEffect(()=>{
    const node=log.current;
    if(node&&!node.matches(":focus-within"))node.scrollTop=node.scrollHeight;
  },[latest?.id,latest?.status,interaction]);
  async function newTest(){
    const draft=await saveDraft();
    if(!draft)return;
    const d=await save<Debug>(`/agents/${draft.id}/debug-sessions`,"POST",{expected_draft_revision:draft.revision});
    if(d)setSelected(d.id);
  }
  return <Section title="对话测试" className="debug-panel" action={<button disabled={!agentId||pending||blocked} onClick={()=>void newTest()}><Plus size={14}/>新建会话</button>}>
    <p className="muted debug-note">调试关闭正式记忆和协作写入。启用的工具仍可能修改外部文件或服务。
      {operator?.role==="developer"&&"调试仅本人可见，需审批的工具会被拒绝。需要审批时请使用正式 Work。"}
    </p>
    <Banner text={error||history.error?.message||runs.error?.message}/>
    {!debug&&<div className="debug-empty">
      <MessagesSquare size={27}/>
      <strong>{agentId?"开始测试当前草稿":"保存草稿后即可测试"}</strong>
      {agentId&&<button disabled={pending||blocked} onClick={()=>void newTest()}><Play size={14}/>开始测试</button>}
    </div>}
    {debug&&<>
      <div className="row-line">
        <Badge>草稿 r{debug.draft_revision}</Badge>
        {(operator?.protocol===2||engine==="codex")&&<Badge>{engineName(engine)}</Badge>}
        <Badge>{plan?.environment.ref||debug.spec_snapshot.execution.target||"默认环境"}</Badge>
      </div>
      <div className="debug-summary">
        <div>模型 · {plan?.runtime.model.id||debug.spec_snapshot.model.ref||"默认"}{plan?.runtime.model.auth_mode==="chatgpt"&&" · ChatGPT Login"}</div>
        {plan?.environment.directory&&<div>目录 · {plan.environment.directory}（{plan.environment.access==="write"?"读写":"只读"}）</div>}
        <div>Skills · {debug.spec_snapshot.skills?.map(r=>r.ref).join("、")||"无"}</div>
        <div>MCP · {debug.spec_snapshot.mcp?.map(r=>r.ref).join("、")||"无"}</div>
      </div>
      {unavailable?<p className="danger">当前部署无法继续 Codex 会话。可将草稿改为 DSH 后新建会话。</p>:
        (dirty||debug.draft_revision!==revision)&&<p className="muted">配置已修改。新建会话后使用最新草稿。</p>}
      {history.data&&history.data.length>1&&<Field label="历史会话"><select value={debug.id} onChange={e=>setSelected(e.target.value)}>{history.data.map(v=><option value={v.id} key={v.id}>草稿 r{v.draft_revision} · {date(v.created_at)}</option>)}</select></Field>}
      <div className="test-log" ref={log}>{runs.data?.slice().reverse().map(r=><div key={r.id}>
        {r.debug_message&&<p className="test-input pre">{r.debug_message}</p>}
        {r.result&&<p className="test-output pre">{r.result}</p>}
        <RunRow run={r}/>
      </div>)}</div>
      <form onSubmit={async e=>{
        e.preventDefault();
        if(await save(`/debug-sessions/${debug.id}/messages`,"POST",{content:message}))setMessage("");
      }}>
        <Field label="测试消息"><textarea rows={3} value={message} onChange={e=>setMessage(e.target.value)}/></Field>
        <div className="row-line"><button className="primary" disabled={!message.trim()||pending||debug.closed||unavailable}><Send size={15}/>发送</button>
          <button type="button" disabled={pending} onClick={async()=>{if(!window.confirm("清除这个测试会话及其日志？"))return;
            setClearing(true);
            try{
              if(await save(`/debug-sessions/${debug.id}`,"DELETE"))setSelected("");
            }finally{setClearing(false);}}}>清除</button>
        </div>
      </form>
    </>}
  </Section>;
}
