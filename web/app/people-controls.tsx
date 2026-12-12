"use client";

import { useEffect, useId, useRef, type ReactNode } from "react";
import { CircleAlert, X } from "lucide-react";
import { Field } from "./components";
import type { Role } from "./data";
import { type AccessPreview, roleDetails, roles } from "./people-data";

export function PeopleDialog({title,children,close,locked,wide=false}:{
  title:string;children:ReactNode;close:()=>void;locked?:boolean;wide?:boolean;
}){
  const dialog=useRef<HTMLDialogElement>(null);
  const heading=useId();
  useEffect(()=>{
    const node=dialog.current!;
    node.showModal();
    return ()=>node.close();
  },[]);
  return <dialog className={"settings-editor people-dialog"+(wide?" wide":"")} ref={dialog} aria-labelledby={heading}
    onCancel={e=>{e.preventDefault();if(!locked)close();}}>
    <div className="modal-heading">
      <h2 id={heading}>{title}</h2>
      <button type="button" className="icon-button" aria-label="关闭" disabled={locked} onClick={close}><X size={17}/></button>
    </div>
    {children}
  </dialog>;
}

export function Password({name="password",label="密码",fresh=false}:{name?:string;label?:string;fresh?:boolean}){
  return <Field label={label}><input type="password" name={name} autoComplete={fresh?"new-password":"current-password"} required/></Field>;
}
export function NewPassword(){
  return <>
    <Password name="new_password" label="新密码" fresh/>
    <Password name="confirm" label="确认新密码" fresh/>
    <p className="editor-hint">使用 8 至 72 字节的独立密码，不能与部署入口的共享口令相同。</p>
  </>;
}
export function Username(){
  return <Field label="用户名"><input name="username" autoCapitalize="none" autoComplete="username" required spellCheck={false}
    maxLength={64} pattern="[A-Za-z0-9][A-Za-z0-9_.@\-]{0,63}" title="以字母或数字开头，可含 . _ @ -，最多 64 个字符"/></Field>;
}
export function Name({value}:{value?:string}){
  return <Field label="姓名"><input name="name" autoComplete="off" defaultValue={value} required/></Field>;
}
export function RoleSelect({role,change,oldRole,label="角色"}:{
  role:Role;change:(role:Role)=>void;oldRole?:Role;label?:string;
}){
  return <>
    <Field label={label}><select value={role} onChange={e=>change(e.target.value as Role)}>
      {Object.entries(roles).map(([key,value])=><option key={key} value={key}>{value}</option>)}
    </select></Field>
    <div className="editor-hint">
      {oldRole && oldRole!==role&&<p><b>{roles[oldRole]} → {roles[role]}</b> · 原登录会话将失效。</p>}
      {roleDetails[role]}
      {oldRole==="admin"&&role!=="admin"&&<p>将失去系统和人员管理、工具审批及核对权限。</p>}
      {oldRole && oldRole!=="viewer" && role==="viewer"&&<p>将失去编辑、派发和验收权限。</p>}
    </div>
  </>;
}

export function Impact({preview}:{preview:AccessPreview}){
  const runs=preview.runs??[];
  const waiting=runs.filter(r=>r.status==="queued").length;
  const rules=preview.automations??[];
  return <div className="people-impact">
    <p><CircleAlert size={15}/> 待撤回 {waiting} 项 · 请求停止 {runs.length-waiting} 项</p>
    {runs.length>0&&<details open>
      <summary>查看受影响的执行</summary>
      <ul>{runs.map(run=><li key={run.id}>
        {run.work_id?<a href={"#/works/"+run.work_id} target="_blank" rel="noreferrer">Work</a>:"调试"} · <code>{run.id}</code> · {run.status==="queued"?"撤回":run.status==="unknown"?"待核对":"请求停止"}
      </li>)}</ul>
      <small>已经完成的外部操作不会撤销。无法确认终态时需由管理员核对。</small>
    </details>}
    {rules.length>0&&<details>
      <summary>继续运行的自动化 · {rules.length}</summary>
      <ul>{rules.map((rule,i)=><li key={i}>{rule}</li>)}</ul>
      <p>请检查 <a href="#/works/schedules" target="_blank" rel="noreferrer">定时计划</a> 和 <a href="#/teams" target="_blank" rel="noreferrer">Team Webhook</a>，必要时暂停或轮换密钥。</p>
    </details>}
  </div>;
}

export function field(data:FormData,name:string){return String(data.get(name)??"");}
