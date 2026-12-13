"use client";

import { BookOpen, Brain, CloudUpload, Copy, Cpu, Maximize2, Monitor, Pencil, Play, Plug, Save, Sparkles } from "lucide-react";
import { useRef, useState } from "react";
import { Avatar, Back, Badge, Banner, developerRequired, Field, Go, Header, Section, Spin } from "./components";
import { Agent, date, Draft, engineName, Resource, ResourceBinding, Spec, useAccess, useData, useFilterState, usePage, Version } from "./data";

const groups=[
  {key:"skills",title:"Skills",kind:"skill",Icon:Sparkles},
  {key:"mcp",title:"MCP 服务",kind:"mcp",Icon:Plug},
  {key:"knowledge",title:"知识来源",kind:"knowledge",Icon:BookOpen},
] as const;
const fieldNames:Record<keyof Spec,string>={
  identity:"身份",instructions:"Prompt",model:"模型",skills:"Skills",mcp:"MCP 服务",knowledge:"知识来源",memory:"长期记忆",execution:"执行环境",
};

function Prompt({spec}:{spec:Spec}){
  const [full,setFull]=useState(false);
  const [feedback,setFeedback]=useState("");
  const field=useRef<HTMLTextAreaElement>(null);
  const {identity:i,instructions}=spec;
  async function copy(){
    try{
      await navigator.clipboard.writeText(instructions);
      setFeedback("已复制");
    }catch{
      field.current?.select();
      setFeedback("已选中，请手动复制");
    }
  }
  const actions=<div className="actions">
    {feedback&&<small role="status">{feedback}</small>}
    <button disabled={!instructions} onClick={()=>void copy()}><Copy size={14}/>复制 Prompt</button>
    <button onClick={()=>setFull(!full)}><Maximize2 size={14}/>{full?"退出全屏":"全屏"}</button>
  </div>;
  return <Section title="身份与 Prompt" action={!full&&actions}>
    <div className="row-line agent-profile">
      <Avatar name={i.name} refUrl={i.avatar_ref}/>
      <div className="grow">
        <strong>{i.name}</strong>
        <p className="muted pre">{i.description||"尚未填写职责"}</p>
        {!!i.tags?.length&&<div className="tags">{i.tags.map((t,index)=><Badge key={index}>{t}</Badge>)}</div>}
      </div>
    </div>
    <div className={full?"prompt-full":""} onKeyDown={e=>{if(e.key==="Escape")setFull(false);}}>
      {full&&actions}
      <Field label="Prompt · Markdown"><textarea ref={field} className="prompt" rows={16} readOnly value={instructions}/></Field>
    </div>
  </Section>;
}

function BindingInfo({binding:b,resource,empty}:{binding:ResourceBinding;resource?:Resource;empty:string}){
  return <div className="resource">
    <strong>{resource?.name||b.ref||empty}</strong>
    {!!b.version&&<Badge>v{b.version}</Badge>}
    {resource&&b.ref&&resource.name!==b.ref&&<p className="muted">{b.ref}</p>}
    {Object.entries(b.options??{}).map(([name,value])=><div key={name} className="property">
      <span>{name}</span><code>{typeof value==="string"?value:JSON.stringify(value)}</code>
    </div>)}
  </div>;
}

function Capabilities({spec:s,resources}:{spec:Spec;resources:Resource[]}){
  const {operator}=useAccess();
  const find=(kind:string,b:ResourceBinding)=>resources.find(r=>(r.kind===kind||kind==="skill"&&r.kind==="skills")
    &&(b.ref?r.ref===b.ref&&(!b.version||b.version===r.version):r.default));
  const model=find("model",s.model);
  const e=s.execution;
  const env=find("execution",{ref:e.target??""});
  return <Section title="能力配置" className="capabilities inspected-capabilities">
    <details open><summary><Cpu className="cap-icon model" size={16}/>模型设置<span>{s.model.ref||"系统默认"}</span></summary>
      {(operator?.protocol===2||e.engine==="codex")&&<div className="property"><span>执行引擎</span><span>{engineName(e.engine)}</span></div>}
      {model&&e.engine==="codex"&&<div className="property"><span>认证方式</span><span>{model.auth_mode==="chatgpt"?"ChatGPT Login":"API Key"}</span></div>}
      <BindingInfo binding={s.model} resource={model} empty="系统默认"/>
    </details>
    {groups.map(({key,title,kind,Icon})=><details key={key}>
      <summary><Icon className={"cap-icon "+key} size={16}/>{title}<span>{s[key]?.length??0} 项</span></summary>
      {s[key]?.length?s[key].map((item,i)=><BindingInfo key={i} binding={item} resource={find(kind,item)} empty="未指定资源"/>):
        <p className="muted">未绑定</p>}
    </details>)}
    <details open><summary><Monitor className="cap-icon environment" size={16}/>执行环境<span>{e.target||"系统默认"}</span></summary>
      {e.engine!=="codex"&&<div className="property"><span>运行配置</span><span>{e.profile||"系统默认"}</span></div>}
      <div className="property"><span>环境</span><span>{env?.name||e.target||"系统默认"}</span></div>
      {env?.access&&<div className="property"><span>目录权限</span><span>{env.access==="write"?"读写":"只读"}</span></div>}
      <div className="property"><span>并发上限</span><span>{e.concurrency??"默认"}</span></div>
      <div className="property"><span>超时</span><span>{e.timeout_seconds?e.timeout_seconds+" 秒":"默认"}</span></div>
    </details>
    <details><summary><Brain className="cap-icon memory" size={16}/>长期记忆<span>{s.memory.ref||"关闭"}</span></summary>
      <BindingInfo binding={s.memory} resource={s.memory.ref?find("memory",s.memory):undefined} empty="关闭"/>
    </details>
  </Section>;
}

function Compare({current,other}:{current:Spec;other:Spec}){
  const changed=(Object.keys(fieldNames) as (keyof Spec)[]).filter(k=>JSON.stringify(current[k])!==JSON.stringify(other[k]));
  return changed.length?<>{changed.map(k=><details key={k}>
    <summary>{fieldNames[k]} · 有变化</summary>
    <div className="transcript"><strong>当前查看</strong><pre>{k==="instructions"?current[k]:JSON.stringify(current[k]??[],null,2)}</pre>
      <strong>对比版本</strong><pre>{k==="instructions"?other[k]:JSON.stringify(other[k]??[],null,2)}</pre></div>
  </details>)}</>:<p className="muted">可见配置相同。</p>;
}

// A separate read view keeps the private debug panel and all its queries unmounted.
export function AgentInspector({agent,version,go}:{agent:Agent;version:string;go:Go}){
  const {readOnly}=useAccess();
  const base="agents/"+agent.id;
  const draft=useData<Draft>("/"+base+"/draft");
  const versions=usePage<Version>("/"+base+"/versions");
  const resources=usePage<Resource>("/agent-resources");
  const [other,setOther]=useFilterState("agent.compare","");
  if(versions.isPending||draft.isPending)return <Spin/>;
  const choices=[
    ...(draft.data?[{key:"draft",label:"当前草稿 · r"+draft.data.revision,spec:draft.data.spec}]:[]),
    ...(versions.data??[]).map(v=>({key:"v"+v.version_no,label:"v"+v.version_no+" · "+date(v.published_at)+(v.published_by?" · "+v.published_by:""),spec:v.spec})),
  ];
  const spec=choices.find(v=>v.key===version)?.spec;
  const compared=choices.find(v=>v.key===other)?.spec;
  const back=<Back onClick={()=>go(base)}>Agent 详情</Back>;
  if(!spec)return <>{back}<Banner text={versions.error?.message||draft.error?.message||"该版本不存在。"}/></>;
  return <>
    {back}
    <Header title={spec.identity.name} meta={<Badge>{version==="draft"?"草稿":version} · 只读</Badge>}>
      {!agent.archived&&(!readOnly?<button onClick={()=>go(base+"/edit")}><Pencil size={15}/>编辑草稿</button>:<>
        <button disabled title={developerRequired}><Save size={15}/>保存草稿</button>
        <button disabled title={developerRequired} className="primary"><CloudUpload size={15}/>发布更新</button>
      </>)}
    </Header>
    <Banner text={resources.error?.message||versions.error?.message||draft.error?.message}/>
    <div className="editor">
      <Prompt spec={spec}/>
      <Capabilities spec={spec} resources={resources.data??[]}/>
      <div className="stack">
        <Section title="版本比较">
          <Field label="当前查看"><select value={version} onChange={e=>go(base+"/"+e.target.value)}>
            {choices.map(v=><option key={v.key} value={v.key}>{v.label}</option>)}
          </select></Field>
          <Field label="对比版本"><select value={other} onChange={e=>setOther(e.target.value)}>
            <option value="">选择对比版本</option>
            {choices.filter(v=>v.key!==version).map(v=><option key={v.key} value={v.key}>{v.label}</option>)}
          </select></Field>
          {compared&&<Compare current={spec} other={compared}/>}
        </Section>
        <Section title="对话测试" action={<button disabled><Play size={14}/>开始测试</button>}>
          <p className="muted">{agent.archived?"已归档的 Agent 不能调试。":readOnly?"调试需要开发者或管理员权限，测试会话仅本人可见。":"请进入草稿编辑器进行测试。"}</p>
        </Section>
      </div>
    </div>
  </>;
}
