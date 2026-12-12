"use client";
import { Archive, Crown, Pencil, Plus, Webhook } from "lucide-react";
import { TeamWebhook } from "./webhook";
import { ArchiveFilter, Authors, Back, ReadOnlyNotice, SearchBox, WriteButton } from "./components";
import { useState } from "react";
import { Activity, Agent, date, Member, query, states, Team, useAccess, useData, useFilterState, usePage, Work } from "./data";
import { Avatar, Badge, Banner, Empty, Field, Go, Header, Section, Spin, useSave } from "./components";

export function Teams({id,mode,go}:{id?:string;mode?:string;go:Go}){
  const {readOnly}=useAccess();
  const [search,setSearch]=useFilterState("teams.search","");
  const [archived,setArchived]=useFilterState("teams.archived",false);
  const list=usePage<Team>("/teams?"+query({q:search,archived:archived?"true":undefined}));
  const agents=usePage<Agent>("/agents?archived=true");
  const detail=useData<Team>(`/teams/${id}`,!!id&&id!=="new");
  const name=(id:string)=>agents.data?.find(a=>a.id===id)?.identity.name??"Agent";
  if(id==="new")return readOnly?<ReadOnlyNotice back="teams" label="团队列表"/>:<TeamEditor agents={agents.data??[]} go={go}/>;
  if(id){
    if(detail.isPending)return <Spin/>;
    if(!detail.data)return <Banner text={detail.error?.message}/>;
    if(mode==="edit"&&!readOnly&&!detail.data.archived)return <TeamEditor key={id} initial={detail.data} agents={agents.data??[]} go={go}/>;
    if(mode==="webhook")return <TeamWebhook key={id} team={detail.data} go={go}/>;
    return <TeamDetail key={id} team={detail.data} name={name} go={go}/>;
  }
  return <>
    <Header title="Teams" count={list.data?.length}><WriteButton className="primary" onClick={()=>go("teams/new")}><Plus size={16}/>新建 Team</WriteButton></Header>
    <div className="toolbar"><SearchBox label="搜索 Team" value={search} onChange={setSearch}/><ArchiveFilter checked={archived} onChange={setArchived}/></div>
    <Banner text={list.error?.message}/>
    {list.isPending?<Spin/>:list.data?.length?<div className="cards">{list.data.map(t=><button className="card" key={t.id} onClick={()=>go(`teams/${t.id}`)}>
      <div className="row-line card-title"><Avatar name={t.name} kind="team" refUrl={t.avatar_ref}/><h2 className="grow">{t.name}</h2>{t.archived&&<Badge>已归档</Badge>}</div>
      <p>{t.description||"暂无描述"}</p><div className="row-line card-footer">
        <span className="team-lead"><Crown size={15}/>{name(t.leader_agent_id)}</span><span className="grow"/>
        <span className="facepile">{t.members.slice(0,4).map(m=>
          <Avatar key={m.agent_id} name={name(m.agent_id)} refUrl={agents.data?.find(a=>a.id===m.agent_id)?.identity.avatar_ref} small/>)}</span>
        <span>{t.members.length} 名成员</span>
      </div>
    </button>)}</div>:<Empty kind="teams" title={search?"没有匹配的 Team":"暂无 Team"} detail={search?"请尝试其他名称。":"发布 Agent 后即可选择队长和成员。"}/>}
  </>;
}

function TeamDetail({team:t,name,go}:{team:Team;name:(id:string)=>string;go:Go}){
  const works=usePage<Work>(`/works?assignee_id=${t.id}`);
  const activities=usePage<Activity>(`/teams/${t.id}/activities`);
  const statuses=usePage<{agent:Agent;active_works:Work[]}>(`/teams/${t.id}/members/status`);
  const {save,error,pending}=useSave();
  return <>
    <Back onClick={()=>go("teams")}>Teams</Back>
    <Header title={t.name} description={t.description} avatar={<Avatar name={t.name} kind="team" refUrl={t.avatar_ref}/>}>
      <button onClick={()=>go(`teams/${t.id}/webhook`)}><Webhook size={16}/>Webhook</button>
      {!t.archived&&<><WriteButton onClick={()=>go(`teams/${t.id}/edit`)}><Pencil size={15}/>编辑 Team</WriteButton><WriteButton className="primary" onClick={()=>go(`works/new/team/${t.id}`)}><Plus size={16}/>派发工作</WriteButton></>}
      <WriteButton disabled={pending} onClick={()=>void save(`/teams/${t.id}/${t.archived?"restore":"archive"}`,"POST",{expected_revision:t.revision})}><Archive size={14}/>{t.archived?"恢复":"归档"}</WriteButton>
    </Header>
    <Banner text={error}/>
    <div className="split">
      <div className="stack">
        <Section title="成员与职责" count={t.members.length}>{t.members.map(m=>{
          const status=statuses.data?.find(s=>s.agent.id===m.agent_id);
          return <div className="row-line item" key={m.agent_id}><Avatar name={name(m.agent_id)} refUrl={status?.agent.identity.avatar_ref}/><div className="grow">
            <button className="text-button" onClick={()=>go(`agents/${m.agent_id}`)}>{name(m.agent_id)}</button>
            <p className="muted">{m.role_description||"未设置职责"}</p>
            {status?.active_works.map(w=><button className="text-button" key={w.id} onClick={()=>go(`works/${w.id}`)}>{w.identifier} · {w.title}</button>)}
          </div>{m.agent_id===t.leader_agent_id&&<Badge tone="leader"><Crown size={13}/>队长</Badge>}</div>;
        })}</Section>
        <Section title="团队 Work" count={works.data?.length}>{works.data?.map(w=><button key={w.id} className="work-link" onClick={()=>go(`works/${w.id}`)}><small>{w.identifier}</small><span className="grow">{w.title}</span><Badge tone={w.status}>{states[w.status]}</Badge></button>)}{!works.data?.length&&<Empty title="暂无 Work"/>}</Section>
      </div>
      <aside className="stack">
        <Section title="团队指令"><p className="pre">{t.instructions||"暂无指令"}</p><Authors value={t}/></Section>
        <Section title="队长活动">{activities.data?.map(a=><div className="item" key={a.id}><Badge tone={a.type}>{({action:"已安排",no_action:"保持现状",failed:"处理失败",webhook:"Webhook 投递"} as Record<string,string>)[a.type]??a.type}</Badge><p>{a.detail}</p><small>{date(a.created_at)}</small></div>)}{!activities.data?.length&&<p className="muted">暂无活动</p>}</Section>
      </aside>
    </div>
  </>;
}
function TeamEditor({initial,agents,go}:{initial?:Team;agents:Agent[];go:Go}){
  const {save,pending,error}=useSave();
  const [value,setValue]=useState({name:initial?.name??"",description:initial?.description??"",instructions:initial?.instructions??"",avatar_ref:initial?.avatar_ref??"",leader_agent_id:initial?.leader_agent_id??"",members:initial?.members??[]});
  const [candidate,setCandidate]=useState("");
  const eligible=agents.filter(a=>!a.archived&&!!a.published_version_id);
  const set=(patch:Partial<typeof value>)=>setValue(v=>({...v,...patch}));
  const add=(agent_id:string,members:Member[])=>members.some(m=>m.agent_id===agent_id)?members:[...members,{agent_id,role_description:""}];
  return <>
    <Back onClick={()=>go(initial?`teams/${initial.id}`:"teams")}>Teams</Back>
    <Header title={initial?"编辑 Team":"新建 Team"} description="队长负责委派、跟进与汇总"/>
    <Banner text={error}/>
    <form className="split" onSubmit={async e=>{
      e.preventDefault();
      const t=await save<Team>(initial?`/teams/${initial.id}`:"/teams",initial?"PUT":"POST",{...value,expected_revision:initial?.revision});
      if(t)go(`teams/${t.id}`);
    }}>
      <Section title="基本信息">
        <Field label="名称"><input required value={value.name} onChange={e=>set({name:e.target.value})}/></Field>
        <Field label="描述"><input value={value.description} onChange={e=>set({description:e.target.value})}/></Field>
        <Field label="头像 URL"><input value={value.avatar_ref} onChange={e=>set({avatar_ref:e.target.value})}/></Field>
        <Field label="团队指令"><textarea rows={7} value={value.instructions} onChange={e=>set({instructions:e.target.value})}/></Field>
        <button className="primary" disabled={pending||!value.leader_agent_id}>保存 Team</button>
      </Section>
      <Section title="队长与成员">
        <Field label="队长"><select required value={value.leader_agent_id} onChange={e=>set({leader_agent_id:e.target.value,members:e.target.value?add(e.target.value,value.members):value.members})}>
          <option value="">选择已发布的 Agent</option>{eligible.map(a=><option key={a.id} value={a.id}>{a.identity.name} · v{a.version_no}</option>)}
        </select></Field>
        {value.members.map(m=><div className="resource" key={m.agent_id}>
          <div className="row-line"><strong className="grow">{agents.find(a=>a.id===m.agent_id)?.identity.name??m.agent_id}</strong>
          {m.agent_id===value.leader_agent_id?<Badge tone="leader"><Crown size={13}/>队长</Badge>:<button type="button" onClick={()=>set({members:value.members.filter(x=>x.agent_id!==m.agent_id)})}>移除</button>}</div>
          <Field label="团队职责"><input value={m.role_description} onChange={e=>set({members:value.members.map(x=>x.agent_id===m.agent_id?{...x,role_description:e.target.value}:x)})}/></Field>
        </div>)}
        <div className="row-line add-member"><select aria-label="选择成员" value={candidate} onChange={e=>setCandidate(e.target.value)}><option value="">选择成员</option>
          {eligible.filter(a=>!value.members.some(m=>m.agent_id===a.id)).map(a=><option key={a.id} value={a.id}>{a.identity.name}</option>)}</select>
          <button type="button" disabled={!candidate} onClick={()=>{set({members:add(candidate,value.members)});setCandidate("");}}><Plus size={14}/>添加</button>
        </div>
      </Section>
    </form>
  </>;
}
