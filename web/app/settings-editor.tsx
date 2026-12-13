"use client";
import { useEffect, useRef, useState } from "react";
import { AlertCircle, Check, CircleHelp, KeyRound, Save, X } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { Banner, Field, useSave } from "./components";
import { api, APIError, date, type Engine, useOperator } from "./data";
import {
  type Catalog, type Credential, type EditTarget, type Environment, type Model, type Operation, type Provider,
  entityPath, purposes, sourceNames,
} from "./settings-data";

const titles={providers:"提供方",models:"模型",environments:"执行环境",credentials:"凭据",rotate:"密钥"};
type FormProps = {catalog:Catalog; target:EditTarget; close:()=>void; saved:(name:string,engine?:Engine)=>void; rotate:(c:Credential)=>void};
export function SettingsEditor(props:FormProps){
  const dialog=useRef<HTMLDialogElement>(null);
  const {target,close}=props;
  const title=target.kind==="rotate"?(target.item.configured?"轮换密钥":"设置密钥"):(target.item?"编辑":"添加")+titles[target.kind];
  useEffect(()=>{
    const node=dialog.current!;
    node.showModal();
    return ()=>node.close();
  },[]);
  return <dialog className="settings-editor" ref={dialog} aria-labelledby="editor-title" onCancel={e=>{e.preventDefault();close();}}>
    <div className="modal-heading">
      <h2 id="editor-title">{title}</h2>
      <button type="button" className="icon-button" aria-label="关闭" onClick={close}><X size={17}/></button>
    </div>
    {target.kind==="rotate" ? <SecretForm item={target.item} close={close}/> : <MetadataForm {...props}/>}
  </dialog>;
}

function value(form:FormData,key:string){return String(form.get(key)??"").trim();}
function metadata(target:EditTarget,form:FormData){
  const read=(key:string)=>value(form,key);
  const common={ref:read("ref"),name:read("name"),enabled:form.has("enabled"),expected_revision:target.item?.revision};
  switch(target.kind){
    case "providers":
      return {...common,credential_ref:read("credential_ref"),endpoint:read("endpoint")};
    case "models":{
      const levels=read("levels").split(/[，,\s]+/).filter(Boolean);
      const schema={...target.item?.options_schema};
      if(levels.length)schema.reasoning_effort={type:"string",enum:[...new Set(levels)]};
      else delete schema.reasoning_effort;
      // A legacy model has no engine. Preserve its existing binding on edit.
      const engine=target.item?target.item.engine:read("engine");
      return {...common,engine:engine||undefined,provider_ref:read("provider_ref")||undefined,model_id:read("model_id"),options_schema:schema};
    }
    case "environments":
      return {...common,kind:read("kind"),workspace_ref:read("workspace_ref"),root:read("root"),cwd:read("cwd"),
        default_directory:read("default_directory"),access:read("access"),scope:read("scope"),capacity:Number(read("capacity"))};
    case "credentials":
      return {ref:common.ref,name:common.name,purpose:read("purpose"),source:read("source"),source_ref:read("source_ref"),endpoint:read("endpoint")};
  }
}
function MetadataForm({catalog,target,close,rotate,saved}:FormProps){
  const {item,kind}=target;
  const {save,pending,error}=useSave();
  return <form onSubmit={async e=>{
    e.preventDefault();
    const body=metadata(target,new FormData(e.currentTarget));
    const path=item?entityPath(kind,item.ref):"/settings/"+kind;
    const result=await save<Model|Provider|Environment|Credential>(path,item?"PUT":"POST",body);
    if(!result)return;
    saved(result.name,"engine" in result?result.engine||undefined:undefined);
    if("writable" in result&&result.writable&&!result.configured)rotate(result);
    else close();
  }}>
    <div className="two">
      <Field label="名称"><input autoFocus required name="name" defaultValue={item?.name} maxLength={100}/></Field>
      <Field label="引用标识"><input required name="ref" pattern="[A-Za-z0-9][A-Za-z0-9_.\-]{0,127}" title="以字母或数字开头，仅含英文字母、数字、下划线、点和连字符" defaultValue={item?.ref}
        placeholder="例如 team-default" autoCapitalize="none" spellCheck={false} readOnly={!!item}/></Field>
    </div>
    {kind==="providers"&&<ProviderFields item={target.item} catalog={catalog}/>}
    {kind==="models"&&<ModelFields item={target.item} catalog={catalog} initial={target.engine}/>}
    {kind==="environments"&&<EnvironmentFields item={target.item} catalog={catalog}/>}
    {kind==="credentials"&&<CredentialFields catalog={catalog}/>}
    {kind!=="credentials"&&<label className="inline"><input type="checkbox" name="enabled" defaultChecked={item?.enabled??true}/>启用{titles[kind]}</label>}
    <Banner text={error}/>
    <footer className="actions">
      <button type="button" onClick={close}>取消</button>
      <button className="primary" disabled={pending}><Save size={15}/>{item?"保存修改":"保存"+titles[kind]}</button>
    </footer>
  </form>;
}

function Endpoint({catalog,current}:{catalog:Catalog;current?:string}){
  const allowed=catalog.runtime.endpoints??[];
  return <Field label="服务地址">{allowed.length?
    <select name="endpoint" required defaultValue={current||allowed[0]}>
      {current&&!allowed.includes(current)&&<option value={current} disabled>{current} · 待映射</option>}
      {allowed.map(url=><option key={url} value={url}>{url}</option>)}
    </select>:
    <input name="endpoint" type="url" required placeholder="https://api.deepseek.com" defaultValue={current}/>}
  </Field>;
}

function ProviderFields({catalog,item}:{catalog:Catalog;item?:Provider}){
  const credentials=catalog.credentials.filter(c=>c.purpose==="model");
  const [selected,setSelected]=useState(item?.credential_ref??"");
  const credential=credentials.find(c=>c.ref===selected);
  return <>
    <Field label="模型凭据">
      <select name="credential_ref" required value={selected} onChange={e=>setSelected(e.target.value)}>
        <option value="">选择已配置的凭据</option>
        {credentials.map(c=><option key={c.ref} value={c.ref} disabled={!c.enabled||!c.configured}>
          {c.name}{!c.enabled?" · 已停用":!c.configured?" · 缺少密钥":""}
        </option>)}
      </select>
    </Field>
    {credential?.endpoint?<Field label="服务地址"><input readOnly name="endpoint" value={credential.endpoint}/></Field>:<Endpoint catalog={catalog} current={item?.endpoint}/>}
    <p className="editor-hint">{credentials.some(c=>c.enabled&&c.configured)?"服务地址必须匹配凭据授权的地址。更换地址请先绑定新的凭据。":"请先到凭据页绑定模型密钥。"}</p>
  </>;
}

function ModelFields({catalog,item,initial}:{catalog:Catalog;item?:Model;initial:Engine}){
  const me=useOperator().data;
  const codex=me?.protocol===2&&!!me.codex_enabled;
  const hasProvider=catalog.providers.some(p=>p.enabled);
  const [engine,setEngine]=useState<Engine|"">(item?item.engine||"":codex&&!hasProvider?"codex":initial);
  const inherited=!!item&&!item.engine;
  return <>
    <Field label="适用 Harness">
      <select name="engine" value={engine} disabled={!!item} onChange={e=>setEngine(e.target.value as Engine)}>
        {inherited&&<option value="">沿用原模型配置</option>}
        <option value="dsh" disabled={!item&&!hasProvider}>DSH{!item&&!hasProvider&&" · 请先添加提供方"}</option>
        <option value="codex" disabled={!codex}>Codex{!codex&&" · 未启用"}</option>
      </select>
      {item&&<small>{inherited?"已有模型保留原绑定。Codex 优先使用系统认证。":"适用 Harness 在创建后固定。"}</small>}
    </Field>
    {engine==="codex"?<p className="editor-hint">Codex 统一使用「运行时」中保存的认证配置。</p>:
    item?.auth_mode!=="chatgpt"&&<Field label="提供方"><select required name="provider_ref" defaultValue={item?.provider_ref||""}>
      <option value="">选择提供方</option>
      {catalog.providers.map(p=><option key={p.ref} value={p.ref} disabled={!p.enabled}>{p.name}{!p.enabled&&" · 已停用"}</option>)}
    </select></Field>}
    <Field label="模型 ID"><input name="model_id" required spellCheck={false} defaultValue={item?.model_id} placeholder={engine==="codex"?"填写 Codex 可用的模型标识":"填写服务支持的模型标识"}/></Field>
    <Field label="推理强度选项（可选）"><input name="levels" defaultValue={item?.options_schema?.reasoning_effort?.enum?.join(", ")} placeholder="多个选项用逗号分隔"/></Field>
    <p className="editor-hint">仅填写当前模型支持的值。留空时 Agent 沿用模型默认配置。</p>
  </>;
}

function EnvironmentFields({catalog,item}:{catalog:Catalog;item?:Environment}){
  const [kind,setKind]=useState<Environment["kind"]>(item?.kind??"local");
  const remote=kind==="remote";
  const preserved=item?.kind===kind?item:undefined;
  const roots=catalog.runtime.roots??[];
  return <>
    <div className="two">
      <Field label="工作区类型"><select name="kind" value={kind} onChange={e=>setKind(e.target.value as Environment["kind"])}>
        <option value="local">本地</option><option value="remote">远程 · dsh-remote</option>
      </select></Field>
      <Field label="可用范围"><select name="scope" defaultValue={item?.scope??"admin"}>
        <option value="admin">仅管理员</option><option value="all">工作空间成员</option>
      </select></Field>
    </div>
    <div key={kind}>
      {remote&&<>
        <Field label="远程工作区引用"><input name="workspace_ref" required defaultValue={preserved?.workspace_ref} placeholder="已登记的 dsh-remote 工作区"/></Field>
        <Field label="宿主机映射目录"><input name="cwd" list="allowed-roots" required defaultValue={preserved?.cwd} placeholder="运行时实际打开的本地工作区"/></Field>
      </>}
      <datalist id="allowed-roots">{roots.map(root=><option value={root} key={root}/>)}</datalist>
      <Field label={remote?"远程根目录":"允许的根目录"}><input name="root" required list={remote?undefined:"allowed-roots"} defaultValue={preserved?.root??(!remote?roots[0]:"")}/></Field>
      <Field label="默认工作目录"><input name="default_directory" defaultValue={preserved?.default_directory} placeholder="留空继承根目录"/></Field>
    </div>
    <div className="two">
      <Field label="访问模式"><select name="access" defaultValue={item?.access||"read"}>
        <option value="read">只读</option><option value="write">读写</option>
      </select></Field>
      <Field label="并发上限"><input required name="capacity" type="number" min={1} max={catalog.runtime.max_concurrency} defaultValue={item?.capacity??1}/></Field>
    </div>
    <p className="editor-hint">{remote?"仅关联已登记的工作区，SSH 凭据仍由远端插件管理。":"仅可使用管理员授权的本地目录。"}保存后可单独核对工作区绑定。</p>
  </>;
}

function CredentialFields({catalog}:{catalog:Catalog}){
  const {runtime}=catalog;
  const sources=runtime.credential_sources??[];
  const [source,setSource]=useState<Credential["source"]>(sources[0]?.source??"managed");
  const [purpose,setPurpose]=useState<Credential["purpose"]>("model");
  const available=(["environment","dsh","managed"] as const).filter(type=>type==="managed"?runtime.managed_credentials:sources.some(row=>row.source===type));
  return <>
    <div className="two">
      <Field label="用途"><select name="purpose" value={purpose} onChange={e=>setPurpose(e.target.value as Credential["purpose"])}>
        {Object.entries(purposes).map(([k,name])=><option key={k} value={k}>{name}</option>)}
      </select></Field>
      <Field label="凭据来源"><select required name="source" value={source} onChange={e=>setSource(e.target.value as Credential["source"])}>
        {available.map(type=><option key={type} value={type}>{sourceNames[type]}</option>)}
      </select></Field>
    </div>
    {source!=="managed"&&<Field label="已授权的凭据引用"><select required name="source_ref" key={source}>
      {sources.filter(item=>item.source===source).map(item=><option value={item.source_ref} key={item.source_ref}>{item.source_ref}</option>)}
    </select></Field>}
    {purpose==="model"&&<Endpoint catalog={catalog}/>}
    <p className="editor-hint">{source==="managed"?"保存凭据名称后，在下一步单独提交密钥。":"仅关联部署已有的凭据，轮换需在原来源完成。"}</p>
  </>;
}

const operationLabels={completed:"写入已完成",failed:"写入失败",unknown:"写入结果待核对",pending:"等待写入结果"};
function SecretForm({item,close}:{item:Credential;close:()=>void}){
  const client=useQueryClient();
  const [op,setOp]=useState<Operation|undefined>(()=>item.pending_operation?{
    operation_id:item.pending_operation,status:"pending",created_at:"",revision:item.revision,ref:item.ref,
  }:undefined);
  const [verified,setVerified]=useState(false);
  const [pending,setPending]=useState(false);
  const [error,setError]=useState("");
  const path=entityPath("credentials",item.ref);
  const secure=window.isSecureContext;
  const locked=op?.status==="unknown"||op?.status==="pending";
  const mutation=async (opId:string,body?:{operation_id:string;expected_revision:number;value:string})=>{
    setError("");setPending(true);
    try{
      const result=body?await api<Operation>(path+"/secret","PUT",body):await api<Operation>(path+"/operations/"+encodeURIComponent(opId));
      setOp(result);
      setVerified(!body);
      await client.invalidateQueries({queryKey:["workspace","default"]});
    }catch(e){
      if(body&&(!(e instanceof APIError)||e.status>=500)){
        setOp({status:"unknown",operation_id:opId,ref:item.ref,revision:item.revision,created_at:new Date().toISOString()});
        setError("未收到写入结果，请先核对操作记录。");
      }else setError((e as Error).message);
    }finally{setPending(false);}
  };
  return <form autoComplete="off" onSubmit={e=>{
    e.preventDefault();
    if(!secure||pending||locked||op?.status==="completed")return;
    const input=e.currentTarget.elements.namedItem("secret") as HTMLInputElement;
    const operation_id=crypto.randomUUID();
    const body={operation_id,expected_revision:item.revision,value:input.value};
    input.value="";
    void mutation(operation_id,body);
  }}>
    <p className="editor-hint"><KeyRound size={15}/> {item.name} · {item.endpoint||purposes[item.purpose]}</p>
    {!secure&&<Banner text="请在 HTTPS 或本机安全环境中提交新密钥。"/>}
    {op?.status!=="completed"&&!locked&&<>
      <Field label="新密钥"><input name="secret" type="password" autoComplete="new-password" required autoFocus disabled={pending||!secure}/></Field>
      <p className="editor-hint">密钥仅在提交时发送，保存后无法查看。{item.reference_count>0&&"轮换会影响引用此凭据的服务。"}</p>
    </>}
    {op&&<div className="notice" role="status">
      <b>{operationLabels[op.status]}</b>{op.message&&<p>{op.message}</p>}
      <p>{date(op.created_at)} · {op.operation_id}</p>
      {locked&&<p>核实原操作结果前请勿重复提交。</p>}
      {verified&&op.status==="unknown"&&<button type="button" disabled={pending} onClick={()=>{
        if(window.confirm("未能核实上次结果，明确改用新操作轮换密钥？"))setOp(undefined);
      }}>改用新操作</button>}
      {op.status==="completed"&&<p>可在模型页面单独测试连接。</p>}
    </div>}
    <Banner text={error}/>
    <footer className="actions">
      <button type="button" onClick={close}>{op?.status==="completed"?"完成":"关闭"}</button>
      {locked?<button type="button" disabled={pending} onClick={()=>void mutation(op.operation_id)}><CircleHelp size={15}/>核对写入</button>:
        op?.status!=="completed"&&<button disabled={pending||!secure} className="primary">{pending?<AlertCircle size={15}/>:<Check size={15}/>}提交新密钥</button>}
    </footer>
  </form>;
}
