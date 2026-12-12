"use client";

import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { ChevronLeft, ChevronRight, Copy, History, KeyRound, LogOut, Pencil, Plus, UserCheck, UserRoundX, UsersRound } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { Avatar, Badge, Banner, Empty, Field, SearchBox, Spin } from "./components";
import { api, date, type Operator, type Role, usePage } from "./data";
import { type AccessPreview, type Audit, type GatewayUser, type Person, type PersonResult,
  roleDetails, roles, sources, statuses, usePeopleRequest } from "./people-data";
import { field, Impact, Name, Password, PeopleDialog, RoleSelect, Username } from "./people-controls";

const actionTitles={
  create:"添加人员", edit:"修改姓名与角色", reset:"重置密码", disable:"停用账号", restore:"恢复账号", logout:"强制退出",
};
type Action=keyof typeof actionTitles;
type Selection={person?:Person;action:Action|"detail"};

function ListFilter({label,value,change,options}:{
  label:string;value:string;change:(v:string)=>void;options:Record<string,string>;
}){
  return <select aria-label={label} value={value} onChange={e=>change(e.target.value)}>
    <option value="">{label}</option>
    {Object.entries(options).map(([key,text])=><option key={key} value={key}>{text}</option>)}
  </select>;
}

function Results<T>({rows,total,reset,render,headers}:{
  rows:T[];total:number;reset:()=>void;render:(row:T)=>ReactNode;headers:string[];
}){
  const [page,go]=useState(0);
  if(!rows.length)return <>
    <Empty title={total?"没有符合条件的记录":"暂无记录"}/>
    {!!total&&<button type="button" onClick={reset}>清空筛选</button>}
  </>;
  const size=12;
  const pages=Math.ceil(rows.length/size);
  const current=Math.min(page,pages-1);
  return <>
    <div className="people-table-wrap"><table className="people-table">
      <thead><tr>{headers.map(label=><th key={label} scope="col">{label}</th>)}</tr></thead>
      <tbody>{rows.slice(current*size,(current+1)*size).map(render)}</tbody>
    </table></div>
    <div className="people-pager row-line">
      <small className="grow">共 {total} 条，匹配 {rows.length} 条</small>
      <button className="icon-button" aria-label="上一页" disabled={!current} onClick={()=>go(current-1)}><ChevronLeft size={15}/></button>
      <small>{current+1} / {pages}</small>
      <button className="icon-button" aria-label="下一页" disabled={current===pages-1} onClick={()=>go(current+1)}><ChevronRight size={15}/></button>
    </div>
  </>;
}
function filterMatch(value:string,query:string){return value.toLowerCase().includes(query.trim().toLowerCase());}

export function Directory({operator}:{operator:Operator}){
  const [audit,setAudit]=useState(false);
  const [target,setTarget]=useState("");
  const [selection,setSelection]=useState<Selection>();
  const people=usePage<Person>("/people");
  const [search,setSearch]=useState("");
  const [role,setRole]=useState("");
  const [status,setStatus]=useState("");
  const [source,setSource]=useState("");
  const [success,setSuccess]=useState("");
  const list=people.data??[];
  function reset(){setSearch("");setRole("");setStatus("");setSource("");}
  function viewHistory(id=""){setSelection(undefined);setSuccess("");setTarget(id);setAudit(true);}
  const visible=list.filter(p=>(!role||p.role===role)&&(!status||p.status===status)&&(!source||p.source===source)&&filterMatch(p.name+" "+p.username,search));
  return <section className="panel directory-panel">
    <div className="people-toolbar row-line">
      <div className="segmented" aria-label="人员管理">
        <button aria-pressed={!audit} onClick={()=>setAudit(false)}><UsersRound size={15}/>人员 <span className="count">{list.length}</span></button>
        <button aria-pressed={audit} onClick={()=>viewHistory()}><History size={15}/>操作记录</button>
      </div>
      {!audit&&<button className="primary" onClick={()=>{setSuccess("");setSelection({action:"create"});}}><Plus size={15}/>添加人员</button>}
    </div>
    {success&&<p className="notice" role="status">{success}</p>}
    {audit?<AuditTrail key={target} target={target}/>:
      people.isError?<><Banner text={people.error.message}/><button onClick={()=>void people.refetch()}>重试</button></>:
      people.isPending?<Spin/>:<>
        <div className="people-filters row-line">
          <SearchBox label="搜索姓名或用户名" value={search} onChange={setSearch}/>
          <ListFilter label="全部角色" value={role} options={roles} change={setRole}/>
          <ListFilter label="全部状态" value={status} options={statuses} change={setStatus}/>
          <ListFilter label="全部来源" value={source} options={sources} change={setSource}/>
        </div>
        <Results rows={visible} key={JSON.stringify([search,role,status,source])} total={list.length} reset={reset}
          headers={["姓名","用户名","来源","角色","状态","最近登录","操作"]}
          render={p=><tr key={p.id}>
            <td><button className="text-button" onClick={()=>setSelection({person:p,action:"detail"})}>
              <span className="row-line"><Avatar name={p.name} kind="human" small/><b>{p.name}{p.id===operator.id?"（我）":""}</b></span>
            </button></td>
            <td>{p.username}</td><td>{sources[p.source]}</td><td>{roles[p.role]}</td><td><Status person={p}/></td>
            <td>{p.last_login_at?date(p.last_login_at):"从未登录"}</td>
            <td><button className="subtle" aria-label={"查看 "+p.name+" 详情"} onClick={()=>{setSuccess("");setSelection({person:p,action:"detail"});}}>详情 <ChevronRight size={13}/></button></td>
          </tr>}/>
      </>}
    {selection&&<PersonSheet key={selection.person?.id??"create"} selection={selection} operator={operator}
      current={list.find(p=>p.id===selection.person?.id)}
      history={viewHistory} close={()=>setSelection(undefined)} saved={setSuccess}/>}
  </section>;
}

function Status({person}:{person:Person}){
  return <Badge tone={person.status==="active"?"published":person.status==="pending"?"unknown":"archived"}>{statuses[person.status]}</Badge>;
}
function PersonSheet({operator,selection,current,close,history,saved}:{
  operator:Operator;selection:Selection;current?:Person;close:()=>void;history:(id:string)=>void;saved:(message:string)=>void;
}){
  const [action,select]=useState(selection.action);
  const [secret,reveal]=useState<PersonResult>();
  const [locked,lock]=useState(false);
  const title=secret?"一次性临时密码":action==="detail"?"账号详情":actionTitles[action];
  return <PeopleDialog title={title} locked={locked} close={close} wide>
    {secret?<TemporaryPassword result={secret} close={close}/>:
      action==="detail"?current?<div className="people-body">
        <div className="row-line account-summary">
          <Avatar name={current.name} kind="human"/>
          <div className="grow"><strong>{current.name}</strong><p className="muted">{current.username} · {sources[current.source]}</p></div>
          <Status person={current}/>
        </div>
        <div className="property"><span>账号标识</span><code>{current.id}</code></div>
        <div className="property"><span>创建时间</span>{new Date(current.created_at).toLocaleString("zh-CN")}</div>
        <div className="property"><span>最近登录</span>{current.last_login_at?new Date(current.last_login_at).toLocaleString("zh-CN"):"从未登录"}</div>
        <div className="property"><span>{roles[current.role]}</span>{roleDetails[current.role]}</div>
        {current.id===operator.id?<p className="notice">请点击工作台右上角的个人账号修改资料。</p>:
          current.source==="gateway"&&<p className="editor-hint">网关账号的凭证和登录会话由身份网关管理。</p>}
        <footer className="actions">
          <button onClick={()=>history(current.id)}><History size={15}/>操作记录</button>
          {current.id!==operator.id&&(current.status==="disabled"?
            <button className="primary" onClick={()=>select("restore")}><UserCheck size={15}/>恢复账号</button>:<>
              <button onClick={()=>select("edit")}><Pencil size={15}/>修改姓名与角色</button>
              {current.source==="local"&&<>
                <button onClick={()=>select("reset")}><KeyRound size={15}/>{current.status==="pending"?"重新签发临时密码":"重置密码"}</button>
                {current.status==="active"&&<button onClick={()=>select("logout")}><LogOut size={15}/>强制退出</button>}
              </>}
              <button className="danger" onClick={()=>select("disable")}><UserRoundX size={15}/>停用账号</button>
            </>)}
        </footer>
      </div>:<Spin/>:
        <PersonForm key={action} action={action} operator={operator} person={current}
          lock={lock} cancel={()=>current?select("detail"):close()} done={res=>{
            saved(actionTitles[action]+"成功 · "+res.person.name);
            if(res.temporary_password)reveal(res);else close();
          }}/>}
  </PeopleDialog>;
}

function TemporaryPassword({result,close}:{result:PersonResult;close:()=>void}){
  const [message,setMessage]=useState("");
  return <div className="people-body">
    <strong>{result.person.name} · {result.person.username}</strong>
    <p className="notice">请单独交给该人员。临时密码仅显示一次，24 小时内有效，首次登录必须修改。遗失后可在账号详情重新签发。</p>
    <Field label="临时密码"><input autoFocus readOnly value={result.temporary_password} onFocus={e=>e.target.select()}/></Field>
    <footer className="actions">
      <small role="status">{message}</small>
      <button onClick={async()=>{
        try{await navigator.clipboard.writeText(result.temporary_password!);setMessage("已复制");}
        catch{setMessage("请选中临时密码手动复制");}
      }}><Copy size={14}/>复制密码</button>
      <button className="primary" onClick={close}>完成</button>
    </footer>
  </div>;
}

function PersonForm({operator,action,person,lock,cancel,done}:{
  operator:Operator; action:Action;person?:Person;lock:(value:boolean)=>void;cancel:()=>void;done:(result:PersonResult)=>void;
}){
  const client=useQueryClient();
  const req=usePeopleRequest();
  const [snapshot,takeSnapshot]=useState(person);
  const [source,setSource]=useState<Person["source"]>(person?.source??"local");
  const [role,setRole]=useState<Role>(person?.role??"viewer");
  const [name,setName]=useState(person?.name??"");
  const [preview,setPreview]=useState<AccessPreview>();
  const [previewError,setPreviewError]=useState("");
  const [attempt,update]=useState(0);
  const creating=action==="create";
  const editing=creating||action==="edit"||action==="restore";
  const previewNeeded=!!snapshot&&action!=="logout"&&(action!=="edit"||role!==snapshot.role);
  const stale=!!person&&snapshot?.revision!==person.revision;
  const proof=action==="reset"||role==="admin"||snapshot?.role==="admin"&&action==="disable";
  const gateway=usePage<GatewayUser>("/people/gateway",creating&&source==="gateway");
  function refresh(){
    req.setError("");req.changed();setPreview(undefined);update(n=>n+1);
    takeSnapshot(person);
  }
  useEffect(()=>{
    if(!previewNeeded||!snapshot)return;
    let disposed=false;
    setPreviewError("");setPreview(undefined);
    api<AccessPreview>("/access/preview?person_id="+encodeURIComponent(snapshot.id))
      .then(res=>{if(!disposed)setPreview(res);}).catch(e=>{if(!disposed)setPreviewError(e.message);});
    return ()=>{disposed=true;};
  },[previewNeeded,snapshot,attempt]);
  async function submit(event:FormEvent<HTMLFormElement>){
    event.preventDefault();
    if(stale||req.pending||previewNeeded&&!preview)return;
    const data=new FormData(event.currentTarget);
    const path=snapshot?"/people/"+encodeURIComponent(snapshot.id)+"/"+action:"/people";
    lock(true);
    try{
      const result=await req.submit<PersonResult>(path,{
        expected_revision:snapshot?.revision??operator.access_revision,
        ...(editing?{name:name.trim(),role}:{}),
        ...(creating?{source,username:field(data,"username").trim()}:{}),
        ...(proof?{proof:field(data,"proof")}:{}),
        ...(previewNeeded?{impact:preview?.impact}:{}),
      });
      if(result){
        done(result);
        void client.invalidateQueries({queryKey:["workspace","default"]});
      }
    }finally{lock(false);}
  }
  return <form onSubmit={submit} onChange={req.changed}>
    {snapshot&&<p className="editor-hint">{snapshot.name} · {snapshot.username} · {roles[snapshot.role]} · {statuses[snapshot.status]}</p>}
    {creating&&<>
      <Field label="账号来源"><select value={source} onChange={e=>setSource(e.target.value as Person["source"])}>
        <option value="local">本地账号</option><option value="gateway">身份网关</option>
      </select></Field>
      {source==="local"?<Username/>:<>
        <Field label="网关用户名"><select name="username" required defaultValue="">
          <option value="">{gateway.isPending?"正在获取名单":gateway.data?.length?"选择许可名单中的账号":"暂无可添加的网关账号"}</option>
          {gateway.data?.map(g=><option key={g.username} value={g.username}>{g.username}</option>)}
        </select></Field>
        <Banner text={gateway.error?.message}/>
      </>}
    </>}
    {editing&&<>
      <Field label="姓名"><input name="name" required value={name} onChange={e=>setName(e.target.value)} autoComplete="off"/></Field>
      <RoleSelect role={role} change={setRole} oldRole={snapshot?.role}/>
    </>}
    {source==="local"&&(creating||action==="restore"||action==="reset")&&<p className="editor-hint">
      {action==="reset"&&"原密码和所有登录会话将立即失效。"}提交后将显示一次性临时密码，需在 24 小时内完成激活。
    </p>}
    {action==="disable"&&<p className="warning">该账号将不能登录，已有会话和临时密码将失效。本人历史记录保留，仍可匿名浏览。</p>}
    {action==="logout"&&<p className="notice">终止该账号的所有登录会话。运行中的工作将继续，用户可以重新登录。</p>}
    {previewNeeded&&(preview?<Impact preview={preview}/>:previewError?<><Banner text={previewError}/><button type="button" onClick={refresh}>重试</button></>:<Spin/>)}
    {proof&&(operator.source==="gateway"?<p className="editor-hint">将使用当前网关管理员身份确认。</p>:<Password name="proof" label="当前管理员密码"/>)}
    {stale&&person&&<div className="warning">
      <p>账号已更新，最新记录为 {person.name} · {roles[person.role]} · {statuses[person.status]}。</p>
      <p>请核对上方拟提交的修改，{person.status!==snapshot?.status?"返回详情重新选择操作。":"确认后更新预览。"}</p>
    </div>}
    <Banner text={req.error}/>
    <footer className="actions">
      <button type="button" onClick={cancel} disabled={req.pending}>取消</button>
      {(stale||(req.error&&req.conflict))&&person?.status===snapshot?.status&&
        <button type="button" onClick={refresh} disabled={req.pending}>更新预览</button>}
      <button className={action==="disable"?"danger":"primary"}
        disabled={req.pending||stale||previewNeeded&&!preview||!!(req.error&&req.conflict&&snapshot)}>
        {action==="edit"?"保存修改":creating?"添加人员":"确认"+actionTitles[action]}
      </button>
    </footer>
  </form>;
}

function AuditTrail({target}:{target:string}){
  const result=usePage<Audit>("/people/audit");
  const [actor,setActor]=useState("");
  const [person,setPerson]=useState(target);
  const [action,setAction]=useState("");
  const [status,setStatus]=useState("");
  const [from,setFrom]=useState("");
  const [to,setTo]=useState("");
  if(result.isError)return <><Banner text={result.error.message}/><button onClick={()=>void result.refetch()}>重试</button></>;
  if(!result.data)return <Spin/>;
  const all=result.data;
  const options=(key:"action"|"result")=>Object.fromEntries(all.map(row=>[row[key],row[key]]));
  const visible=all.filter(row=>{
    const when=new Date(row.created_at);
    const day=[when.getFullYear(),String(when.getMonth()+1).padStart(2,"0"),String(when.getDate()).padStart(2,"0")].join("-");
    return (!action||action===row.action)&&(!status||status===row.result)&&
      filterMatch(row.actor_name+" "+row.actor,actor)&&filterMatch(row.target_name+" "+row.target,person)
      &&(!from||day>=from)&&(!to||day<=to);
  });
  const reset=()=>{setActor("");setPerson("");setAction("");setStatus("");setFrom("");setTo("");};
  return <>
    <div className="people-filters row-line">
      <input placeholder="操作者" aria-label="操作者" value={actor} onChange={e=>setActor(e.target.value)}/>
      <input placeholder="目标人员" aria-label="目标人员" value={person} onChange={e=>setPerson(e.target.value)}/>
      <ListFilter label="全部操作" options={options("action")} value={action} change={setAction}/>
      <ListFilter label="全部结果" options={options("result")} value={status} change={setStatus}/>
      <input type="date" aria-label="开始日期" value={from} max={to||undefined} onChange={e=>setFrom(e.target.value)}/>
      <span className="muted">至</span>
      <input type="date" aria-label="结束日期" value={to} min={from||undefined} onChange={e=>setTo(e.target.value)}/>
      <button className="subtle" onClick={reset}>清空筛选</button>
    </div>
    <Results key={JSON.stringify([actor,person,action,status,from,to])} rows={visible} total={all.length} reset={reset}
      headers={["操作时间","操作者","操作","目标","变更记录","结果"]}
      render={row=><tr key={row.id}>
        <td>{new Date(row.created_at).toLocaleString("zh-CN")}</td>
        <td title={row.actor}>{row.actor_name||row.actor||"访客"}</td>
        <td>{row.action}</td>
        <td title={row.target}>{row.target_name||row.target||"—"}</td>
        <td>{(row.before||row.after)&&<p>{translated(row.before)} → {translated(row.after)}</p>}
          <details><summary>请求详情</summary><code>{row.request_id}</code><p>身份 · {row.actor}</p><p>目标 · {row.target}</p></details>
        </td>
        <td><Badge tone={row.result==="成功"?"published":"failed"}>{row.result}</Badge></td>
      </tr>}/>
  </>;
}

const labels:Record<string,string>={...roles,...statuses,open:"开放模式",managed:"权限管理",legacy:"旧版",setup:"未初始化"};
function translated(value:string){
  const segments=value.split(" · ");
  return segments.map((v,i)=>segments.length===3&&i===0?v:labels[v]??v).join(" · ")||"—";
}
