"use client";
import {
  Activity, Archive, ArrowLeft, Bot, CalendarClock, CircleCheck, FileText, UsersRound,
  History, Layers3, Search, Settings2, Sparkles, Terminal, Webhook, X, type LucideIcon,
} from "lucide-react";
import { Avatar, Badge, EmptyIcon } from "./visuals";
export { Avatar, Badge } from "./visuals";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { api, engineName, Preview, TargetScope, useAccess } from "./data";

export type Go = (path: string)=>void;
export const developerRequired="需要开发者或管理员权限";
export function WriteButton({disabled,title,...props}:React.ComponentProps<"button">){
  const {readOnly}=useAccess();
  return <button {...props} disabled={readOnly||disabled} title={readOnly?developerRequired:title}/>;
}
export function ReadOnlyNotice({back,label}:{back:string;label:string}){
  return <p className="notice">当前为只读模式，{developerRequired}。<a href={"#/"+back}>返回{label}</a></p>;
}
export function Authors({value}:{value:{created_by?:string;updated_by?:string}}){
  return <>
    {value.created_by&&<div className="property"><span>创建人</span><span>{value.created_by}</span></div>}
    {value.updated_by&&<div className="property"><span>最后修改人</span><span>{value.updated_by}</span></div>}
  </>;
}
export function useSave() {
  const client=useQueryClient();
  const [error,setError]=useState("");
  const [pending,setPending]=useState(false);
  const busy=useRef(false);
  const save=useCallback(async <T,>(path:string,method:string,body?:unknown):Promise<T|undefined>=>{
    if(busy.current)return;
    busy.current=true;setPending(true);setError("");
    try{
      const result=await api<T>(path,method,body);
      await client.invalidateQueries({queryKey:["workspace","default"]});
      return result;
    }catch(e){setError((e as Error).message);}
    finally{busy.current=false;setPending(false);}
  },[client]);
  return {save,error,pending,setError};
}
export function Banner({text}:{text?:string}){return text?<div className="warning" role="alert">{text}</div>:null;}
export function Empty({title,detail,kind}:{title:string;detail?:string;kind?:"works"|"teams"|"agents"}){
  return <div className="empty">{kind&&<EmptyIcon kind={kind}/>}<strong>{title}</strong>{detail&&<p>{detail}</p>}</div>;
}
export function Spin(){return <div className="empty" role="status">载入中…</div>;}

export function Back({children,onClick}:{children:React.ReactNode;onClick:()=>void}){
  return <button className="back" onClick={onClick}><ArrowLeft size={15}/>{children}</button>;
}

export function SearchBox({value,onChange,label,placeholder}:{
  value:string;onChange:(text:string)=>void;label:string;placeholder?:string;
}){
  const input=useRef<HTMLInputElement>(null);
  useEffect(()=>{
    const focus=(e:KeyboardEvent)=>{
      if(e.key!=="/"||e.metaKey||e.ctrlKey||e.altKey||e.isComposing)return;
      if(e.target instanceof HTMLElement&&(e.target.matches("input,textarea,select")||e.target.isContentEditable))return;
      e.preventDefault();
      input.current?.focus();
    };
    document.addEventListener("keydown",focus);
    return ()=>document.removeEventListener("keydown",focus);
  },[]);
  return <div className="search-box">
    <Search size={16}/>
    <input ref={input} aria-label={label} placeholder={placeholder??label} value={value}
      onChange={e=>onChange(e.target.value)}
      onKeyDown={e=>{if(e.key==="Escape"){onChange("");input.current?.blur();}}}/>
    {value?<button className="icon-button" aria-label="清空搜索" onClick={()=>{onChange("");input.current?.focus();}}><X size={14}/></button>:<kbd>/</kbd>}
  </div>;
}

export function ArchiveFilter({checked,onChange}:{checked:boolean;onChange:(v:boolean)=>void}){
  return <button className="archive-filter" type="button" aria-pressed={checked} onClick={()=>onChange(!checked)}>
    {checked?<CircleCheck size={15}/>:<Archive size={15}/>}包含归档
  </button>;
}

export function FilterSelect({label,value,icon:Icon,children,onChange}:{
  label:string;value:string;icon:LucideIcon;children:React.ReactNode;onChange:(v:string)=>void;
}){
  return <div className={`filter-select ${value?"has-value":""}`}>
    <Icon size={15}/><select aria-label={label} value={value} onChange={e=>onChange(e.target.value)}>{children}</select>
  </div>;
}
export function Field({label,children}:{label:string;children:React.ReactNode}){
  return <label className="field"><span>{label}</span>{children}</label>;
}

const sectionIcons:Record<string,LucideIcon>={
  "工作目标":FileText,"工作内容":FileText,"子 Work":Layers3,"结果与产物":CircleCheck,"协作时间线":History,
  "属性":Settings2,"执行日志":Terminal,"执行记录":Terminal,"发布版本":History,"版本比较":History,"能力与状态":Sparkles,
  "所属 Team":UsersRound,"成员与职责":UsersRound,"团队 Work":Layers3,"团队指令":FileText,"队长活动":Activity,
  "身份与 Prompt":Bot,"能力配置":Settings2,"对话测试":Terminal,"队长与成员":UsersRound,
  "基本信息":FileText,"分配":UsersRound,"输入与资料":Layers3,
  "接收地址":Webhook,"过滤与触发":Settings2,"Work 模板":FileText,"测试过滤":Terminal,
  "接收概览":Activity,"投递记录":History,"Webhook 投递":Webhook,
  "定时跟进":CalendarClock,"定时派发":CalendarClock,"派发计划":CalendarClock,"计划预览":CalendarClock,
  "触发历史":History,"变更记录":History,"跟进要求":FileText,"派发规则":Settings2,
};
export function Section({title,children,action,count,className=""}:{
  title:string;children:React.ReactNode;action?:React.ReactNode;count?:number;className?:string;
}){
  const Icon=sectionIcons[title];
  return <section className={`panel ${className}`}>
    <header className="panel-head">
      <h2>{Icon&&<Icon size={17}/>}{title}{count!=null&&<small className="count">{count}</small>}</h2>
      {action}
    </header>
    {children}
  </section>;
}
export function Header({title,description,children,count,avatar,meta}:{
  title:string;description?:string;children?:React.ReactNode;count?:number;avatar?:React.ReactNode;meta?:React.ReactNode;
}){
  return <header className="page-head">
    <div className="page-title">{avatar}<div>
      <div className="title-line"><h1>{title}</h1>{meta}{count!=null&&<small className="count">{count}</small>}</div>
      {description&&<p>{description}</p>}
    </div></div>
    {children&&<div className="actions">{children}</div>}
  </header>;
}

function ScopePreview({target}:{target:TargetScope}){
  const source=({work:"Work 指定",agent:"Agent 默认",system:"系统默认"} as Record<string,string>)[target.environment_source??""];
  if(!target.environment_ref&&!target.model_ref)return null;
  return <div className="target-scope">
    {target.environment_ref&&<div>{source&&source+" · "}{target.environment_ref} {target.access==="read"?"只读":target.access==="write"?"读写":""}</div>}
    {target.directory&&<div>{target.directory}</div>}
    {target.model_ref&&<div>{engineName(target.engine)} · {target.model_ref}</div>}
  </div>;
}
export function PreviewTargets({preview,selected,suppress,onSuppress,onSelect}:{preview?:Preview;selected?:Record<string,string>;suppress?:string[];onSuppress?:(value:string[])=>void;onSelect?:(id:string,context:string)=>void}){
  if(!preview)return null;
  return <div className="preview" aria-label="派发预览">{preview.targets.map((t,i)=>{
    const agent=t.agent_id;
    const reason=t.source && ({assignment:"分配工作",mention:"提及",reply:"回复",thread:"继续讨论",assignee:"负责人",scheduled_follow_up:"定时跟进"} as Record<string,string>)[t.source];
    return <div key={i} className="preview-row">
      {agent&&onSuppress&&t.outcome!=="unavailable"&&<input type="checkbox" aria-label={`触发 ${t.agent_name??agent}`} checked={!suppress?.includes(agent)} onChange={e=>onSuppress(e.target.checked?suppress?.filter(x=>x!==agent)??[]:[...(suppress??[]),agent])}/>}
      {t.agent_name&&<Avatar name={t.agent_name} small/>}
      <span>{t.agent_name||t.reason||"未分配"} {t.version_no? <Badge>v{t.version_no}</Badge>:null}</span>
      {t.agent_name&&(t.reason||reason)&&<small>{t.reason||reason}</small>}
      <ScopePreview target={t}/>
      {!!t.members?.length&&<details className="member-scopes" open={t.members.some(m=>!!m.reason)}>
        <summary>团队环境 · {t.members.length} 名成员</summary>
        {t.members.map(m=><div key={m.agent_id}><strong>{m.agent_name}</strong><ScopePreview target={m}/>
          {m.reason&&<p className="danger">{m.reason}</p>}</div>)}
      </details>}
      {t.outcome==="needs_context"&&agent&&t.context_ref&&onSelect&&<button type="button" onClick={()=>onSelect(agent,t.context_ref!)} aria-pressed={selected?.[agent]===t.context_ref}>采用 {t.context_ref}</button>}
    </div>;
  })}</div>;
}
