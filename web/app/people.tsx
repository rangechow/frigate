"use client";

import { useEffect, useState, type FormEvent } from "react";
import { ChevronDown, Eye, LockKeyhole, LogIn, LogOut, ShieldCheck, UserRound } from "lucide-react";
import { Banner, Badge, Spin } from "./components";
import { api, type Operator, refreshIdentity, type Role, useOperator } from "./data";
import { type AccessPreview, newPasswordError, roles, usePeopleRequest } from "./people-data";
import { field, Impact, Name, NewPassword, Password, PeopleDialog, Username } from "./people-controls";
import { Directory } from "./people-directory";
import { WorkMark } from "./visuals";
import "./people.css";

export function AccountControl(){
  const me=useOperator().data;
  const [open,setOpen]=useState(false);
  if(!me)return null;
  if(me.mode==="open")return <a className="access-open" href="#/settings/people" title="所有访问者都有管理员权限">
    <LockKeyhole size={13}/> 开放模式
  </a>;
  const legacy=me.mode==="legacy";
  const role=legacy?({user:"共享访问",approver:"审批员",resolver:"核对员",admin:"管理员"} as Record<string,string>)[me.scope]:roles[me.role];
  return <div className="account-control">
    {legacy?<a className="access-open" href="#/settings/people">迁移权限</a>:me.role==="viewer"&&<Badge tone="artifact-kind"><Eye size={14}/>只读模式</Badge>}
    {me.logged_in?<button className="account-trigger" onClick={()=>setOpen(true)}>
      <UserRound size={15}/><span>{me.name||me.username||me.id}</span><small>{role}</small><ChevronDown size={14}/>
    </button>:(!legacy||me.login_enabled)&&<button className="account-trigger" onClick={()=>setOpen(true)}><LogIn size={15}/>登录</button>}
    {open&&<AccountDialog me={me} close={()=>setOpen(false)}/>}
  </div>;
}

function AccountDialog({me,close}:{me:Operator;close:()=>void}){
  const req=usePeopleRequest();
  const [mustChange,activate]=useState(false);
  const [changePassword,setChangePassword]=useState(false);
  const profile=me.logged_in;
  const local=me.source==="local";
  const legacy=me.mode==="legacy";
  const title=profile?"个人账号":mustChange?"设置个人密码":legacy?"管理员登录":"登录 Frigate";
  async function onSubmit(event:FormEvent<HTMLFormElement>){
    event.preventDefault();
    const data=new FormData(event.currentTarget);
    const password=field(data,"password");
    const new_password=field(data,"new_password");
    if(mustChange||changePassword){
      const error=newPasswordError(new_password,field(data,"confirm"));
      if(error||password===new_password){req.setError(error||"新密码不能与原密码相同");return;}
    }
    const body=profile?{name:field(data,"name").trim(),password,new_password}
      :legacy?{password}:{username:field(data,"username").trim(),password,new_password};
    const result=await req.submit<{must_change?:boolean}>(profile?"/auth/profile":"/auth/login",body);
    if(result?.must_change){activate(true);return;}
    if(result)refreshIdentity();
  }
  return <PeopleDialog title={title} locked={req.pending} close={close}>
    <form onSubmit={onSubmit} onChange={req.changed}>
      {profile?<div className="account-summary row-line">
        <span className="settings-symbol"><UserRound size={20}/></span>
        <div className="grow"><strong>{me.name||me.username||me.id}</strong>
          <p className="muted">{[me.username,me.source==="gateway"?"网关":legacy?"原有账号":"本地账号"].filter(Boolean).join(" · ")}</p>
        </div><Badge>{roles[me.role]||me.scope}</Badge>
      </div>:null}
      {profile&&local&&<>
        <Name value={me.name}/>
        <label className="inline people-option"><input type="checkbox" checked={changePassword} onChange={e=>setChangePassword(e.target.checked)}/>同时修改密码</label>
      </>}
      {profile&&me.source==="gateway"&&<p className="editor-hint">账号由身份网关验证。请在网关修改个人信息或退出登录。</p>}
      {!profile&&!legacy&&<Username/>}
      {(!profile||changePassword)&&<Password label={changePassword?"当前密码":mustChange?"临时密码":legacy?"管理员密码":"密码"}/>}
      {mustChange&&<div className="notice">首次登录或密码已重置，请设置个人密码后继续。</div>}
      {(mustChange||changePassword)&&<NewPassword/>}
      <Banner text={req.error}/>
      <footer className="actions">
        {profile&&me.source!=="gateway"&&<button type="button" className="danger" disabled={req.pending} onClick={async()=>{
          if(await req.submit("/auth/logout",{}))refreshIdentity();
        }}><LogOut size={15}/>退出登录</button>}
        <button type="button" onClick={close} disabled={req.pending}>{profile&&!local?"关闭":"取消"}</button>
        {(!profile||local)&&<button className="primary" disabled={req.pending}>
          {profile?"保存修改":mustChange?"设置密码并登录":"登录"}
        </button>}
      </footer>
    </form>
  </PeopleDialog>;
}

function setupTitle(me:Operator){
  if(me.mode==="managed")return "关闭权限管理";
  if(me.mode==="legacy")return "迁移人员与权限";
  if(me.initialized)return "重新开启权限管理";
  return "开启权限管理";
}

export function SetupPage({operator}:{operator:Operator}){
  return <main className="access-setup">
    <div className="row-line access-brand"><WorkMark/>Frigate</div>
    <section className="panel access-setup-card">
      <h1>初始化工作台</h1>
      <p className="muted">验证部署者身份，设置首位管理员后即可使用工作台。</p>
      <ModeForm operator={operator}/>
    </section>
  </main>;
}

export function People({operator}:{operator:Operator}){
  const [show,setShow]=useState(false);
  const managed=operator.mode==="managed";
  const legacy=operator.mode==="legacy";
  return <div className="stack">
    <section className="panel people-mode">
      <span className="settings-symbol"><ShieldCheck size={21}/></span>
      <div className="grow">
        <div className="row-line"><h2>访问控制</h2><Badge tone={managed?"published":"unknown"}>{managed?"权限管理已开启":legacy?"待迁移":"开放模式"}</Badge></div>
        <p className="muted">{managed?"未登录时可只读浏览全部业务内容。登录后按账号角色授权。":
          legacy?"当前保留原有登录方式。迁移前请核对网关角色、访客可读内容和正在执行的工作。":
          "所有能进入工作台的人都拥有管理员权限。仅向访客展示内容时，请先开启权限管理。"}</p>
      </div>
      <button className={managed?"danger":"primary"} onClick={()=>setShow(true)}>{setupTitle(operator)}</button>
    </section>
    {show&&<PeopleDialog title={setupTitle(operator)} wide close={()=>setShow(false)}>
      <ModeForm operator={operator} close={()=>setShow(false)}/>
    </PeopleDialog>}
    {managed&&<Directory operator={operator}/>}
  </div>;
}

function ModeForm({operator:me,close}:{operator:Operator;close?:()=>void}){
  const req=usePeopleRequest();
  const closing=me.mode==="managed";
  const first=!me.initialized;
  const gateway=closing?me.source==="gateway":me.setup_method==="gateway";
  const [preview,setPreview]=useState<AccessPreview>();
  const [proof,setProof]=useState("");
  const [mustChange,activate]=useState(false);
  const [assign,setAssign]=useState<Record<string,Role>>({});
  const [loadKey,reload]=useState(0);
  const [loadError,setLoadError]=useState("");
  const showProof=first&&!preview;
  useEffect(()=>{
    if(first)return;
    let cancelled=false;
    setLoadError("");
    api<AccessPreview>("/access/preview")
      .then(response=>{if(!cancelled)setPreview(response);})
      .catch(e=>{if(!cancelled)setLoadError(e.message);});
    return ()=>{cancelled=true;};
  },[first,loadKey]);
  async function onSubmit(event:FormEvent<HTMLFormElement>){
    event.preventDefault();
    const form=new FormData(event.currentTarget);
    if(showProof){
      const verification=field(form,"proof");
      const result=await req.submit<AccessPreview>("/access/preview",{proof:verification});
      if(result){
        setProof(verification);
        setPreview(result);
        setAssign(Object.fromEntries((result.gateway_users||[]).map(u=>[u.username,u.role])));
      }
      return;
    }
    if(!preview)return;
    const password=field(form,"password");
    const new_password=field(form,"new_password");
    if(!gateway&&!closing&&(first||mustChange)){
      const error=newPasswordError(new_password,field(form,"confirm"));
      if(error||password===new_password){req.setError(error||"新密码不能与临时密码相同");return;}
    }
    const result=await req.submit<{must_change?:boolean}>("/access/mode",{
      expected_revision:preview.revision,impact:preview.impact,enabled:!closing,
      proof:closing?field(form,"proof"):proof,
      name:field(form,"name").trim(),username:field(form,"username").trim(),
      password:first?new_password:password,new_password:mustChange?new_password:undefined,
      gateway_roles:first?assign:undefined,
    });
    if(result?.must_change){activate(true);return;}
    if(result){
      window.location.hash="/settings/people";
      refreshIdentity();
    }
  }
  function restart(){
    setPreview(undefined);setProof("");setAssign({});activate(false);req.changed();req.setError("");reload(n=>n+1);
  }
  if(!first&&!preview)return loadError?<div className="people-body">
    <Banner text={loadError}/><button onClick={restart}>重试</button>
  </div>:<Spin/>;
  return <form onSubmit={onSubmit} onChange={req.changed} className="mode-form">
    {showProof?<div key="proof">
      <p className="access-step">第 1 步 · 验证部署者</p>
      <p className="editor-hint">{gateway?"将使用当前网关管理员身份验证。":me.setup_method==="code"?
        "请向部署人员索取本次初始化码。该码仅用于首次开启权限管理。":
        "请输入部署时设置的独立管理员密码。共享访问口令不能用于初始化。"}</p>
      {!gateway&&<Password name="proof" label={me.setup_method==="code"?"初始化码":"部署管理员密码"}/>}
      <p className="muted">验证后可检查本次切换对执行和人员的影响，确认前不会改变访问权限。</p>
    </div>:<div key="confirm">
      {first&&<p className="access-step">第 2 步 · 确定首位管理员</p>}
      {closing?<div className="warning">
        <strong>关闭后，所有能进入工作台的人都将拥有管理员权限。</strong>
        <p>他们可以启动真实执行、审批工具调用、修改 Agent 和系统配置。名册、角色、停用状态及历史都会保留。个人会话将失效。</p>
      </div>:<div className="editor-hint">开启后，未登录者可浏览整个工作台，包括草稿、Prompt、评论、Webhook 输入和模型输出。请确认这些内容适合展示。</div>}
      {preview&&<Impact preview={preview}/>}
      {gateway?<p className="editor-hint">将使用当前网关管理员身份{me.username?"「"+me.username+"」":""}确认本次操作。</p>:
        closing?<Password name="proof" label="当前管理员密码"/>:<>
          {first?<Name/>:<p className="access-step">使用已有管理员账号登录</p>}
          <Username/>
          {first?<NewPassword/>:<><Password label={mustChange?"临时密码":"密码"}/>{mustChange&&<NewPassword/>}</>}
        </>}
      {!!preview?.gateway_users?.length&&first&&<section className="gateway-review">
        <h3>核对网关角色</h3>
        <p className="muted">原审批和核对权限收归管理员。开发者可管理定时计划和 Webhook。迁移后角色以人员名册为准。</p>
        {preview.gateway_users.map(g=><label key={g.username} className="row-line">
          <span className="grow">{g.username} · {g.old_role}</span>
          <select value={assign[g.username]} onChange={e=>setAssign({...assign,[g.username]:e.target.value as Role})}>
            {Object.entries(roles).map(([v,label])=><option key={v} value={v}>{label}</option>)}
          </select>
        </label>)}
      </section>}
      <label className="inline people-option"><input type="checkbox" required/>我已确认访问范围和受影响的执行</label>
    </div>}
    <Banner text={req.error}/>
    <footer className="actions">
      {close&&<button type="button" onClick={close} disabled={req.pending}>取消</button>}
      {((first&&!showProof)||(req.error&&req.conflict))&&<button type="button" onClick={restart} disabled={req.pending}>{first?"重新验证":"刷新预览"}</button>}
      <button className={closing?"danger":"primary"} disabled={req.pending||(!!req.error&&req.conflict)}>
        {showProof?"验证并继续":closing?"确认关闭":first&&!gateway?"创建并开启":"确认开启"}
      </button>
    </footer>
  </form>;
}
