"use client";
import { useId } from "react";
import { useOperator, type Engine, type Resource, type ResourceBinding } from "./data";
import { Field } from "./components";

export const available=(resource:Resource)=>!resource.status||resource.status==="available";
const statusNames:Record<string,string>={disabled:"已停用",unconfigured:"未配置",unavailable:"不可用",unresolved:"待映射"};
function optionName(r:Resource){
  const info=available(r)?"":statusNames[r.status!]||"不可用";
  return [r.name,r.version?"v"+r.version:"",info].filter(Boolean).join(" · ");
}
export function EngineSelect({label,value,change,enabled}:{label:string;value?:Engine;change:(engine:Engine)=>void;enabled:boolean}){
  return <select aria-label={label} value={value||"dsh"} onChange={e=>change(e.target.value as Engine)}>
    <option value="dsh">DSH</option>
    <option value="codex" disabled={!enabled}>Codex{!enabled&&" · 未配置"}</option>
  </select>;
}

export function harnessModels(resources:Resource[],engine:Engine):Resource[]{
  return resources.filter(m=>m.kind==="model"&&(!m.engine||m.engine===engine)&&
    (engine==="codex"?m.codex_supported!==false:m.auth_mode!=="chatgpt")).map(model=>{
    if(engine==="dsh")return model;
    const effort=model.options_schema?.reasoning_effort;
    const levels=effort?.enum?.filter(level=>["none","minimal","low","medium","high","xhigh"].includes(level));
    // A legacy model's status may describe its DSH provider. The server
    // evaluates the effective Codex provider separately.
    return {...model,status:model.codex_supported?"available":model.status,
      options_schema:effort&&levels?.length?{reasoning_effort:{...effort,enum:levels}}:{}};
  });
}

export function ResourceSelect({label,empty,resources,value,change,legacy=false}:{
  label:string;empty:string;resources:Resource[];value:string;change:(v:string)=>void;legacy?:boolean;
}){
  const id=useId();
  const current=resources.find(r=>r.ref===value);
  const missing=value&&!current&&!legacy;
  return <Field label={label}>
    {legacy?<><input list={id} placeholder={empty} value={value} onChange={e=>change(e.target.value)}/>
      <datalist id={id}>{resources.map(r=><option key={r.ref} value={r.ref}>{optionName(r)}</option>)}</datalist></>:
      <select aria-label={label} value={value} onChange={e=>change(e.target.value)}>
        <option value="">{empty}</option>
        {missing&&<option value={value} disabled>{value} · 待映射</option>}
        {resources.map(r=><option key={r.ref} value={r.ref} disabled={!available(r)}>{optionName(r)}</option>)}
      </select>}
    {(missing||current&&!available(current))&&<small className="danger">当前引用不可用，请重新选择。</small>}
  </Field>;
}

export function EnvironmentSelect({resources,target,directory,change,empty,legacy=false}:{
  resources:Resource[];target?:string;directory?:string;change:(ref:string,directory:string)=>void;empty:string;legacy?:boolean;
}){
  const environments=resources.filter(r=>r.kind==="execution");
  const selected=environments.find(r=>target?r.ref===target:r.default);
  const defaultName=environments.find(r=>r.default)?.name;
  return <>
    <ResourceSelect label="执行环境" empty={empty+(defaultName&&empty==="系统默认"?" · "+defaultName:"")}
      resources={environments} value={target||""} change={v=>change(v,"")} legacy={legacy}/>
    <Field label="工作目录"><input placeholder={selected?.default_directory||"继承环境目录"} value={directory??""}
      onChange={e=>change(target||"",e.target.value)}/>
      {selected?.access&&(target||empty==="系统默认")&&<small>{selected.access==="write"?"可读写":"只读"} · 仅限已授权目录</small>}
    </Field>
  </>;
}

export function BindingSelect({label,empty,resources,binding,change,legacy=false,showDefault=false}:{
  label:string;empty:string;resources:Resource[];binding:ResourceBinding;change:(b:ResourceBinding)=>void;legacy?:boolean;showDefault?:boolean;
}){
  const current=resources.find(r=>r.ref===binding.ref&&(!binding.version||r.version===binding.version));
  const fallback=showDefault&&!binding.ref?resources.find(r=>r.default):undefined;
  const selected=current??fallback;
  const options=selected?.options_schema??{};
  const missing=!!binding.ref&&!current;
  const key=(r:Resource|ResourceBinding)=>JSON.stringify([r.ref,r.version??""]);
  const memory=!legacy&&selected?.kind==="memory";
  const mcp=!legacy&&selected?.kind==="mcp";
  const entries=Object.entries(options).filter(([name,schema])=>schema.type==="string"&&!(memory&&name==="write")&&!(mcp&&name==="tools"));
  const invalid=Object.entries(binding.options??{}).some(([k,v])=>{
    if(memory&&k==="write")return typeof v!=="boolean";
    if(mcp&&k==="tools")return !Array.isArray(v)||v.some(t=>typeof t!=="string"||options.tools?.enum?.length&&!options.tools.enum.includes(t));
    return !options[k]?.enum?.includes(String(v));
  });
  const option=(name:string,value:string|boolean|string[]|undefined)=>{
    const next={...binding.options};
    if(value!==undefined&&value!=="")next[name]=value;else delete next[name];
    change({...binding,options:Object.keys(next).length?next:undefined});
  };
  return <>
    {legacy?<ResourceSelect label={label} empty={empty} resources={resources} value={binding.ref} legacy
      change={ref=>change({ref,version:resources.find(r=>r.ref===ref)?.version})}/>:<Field label={label}>
      <select aria-label={label} value={binding.ref?key(current??binding):""} onChange={e=>{
        const resource=resources.find(r=>key(r)===e.target.value);
        change(resource?{ref:resource.ref,version:resource.version}:{ref:""});
      }}>
        <option value="">{empty}{fallback?" · "+fallback.name:""}</option>
        {missing&&<option disabled value={key(binding)}>{binding.ref} · 待映射</option>}
        {resources.map(r=><option key={key(r)} value={key(r)} disabled={!available(r)}>{optionName(r)}</option>)}
      </select>
      {(missing||selected&&!available(selected))&&<small className="danger">请核对资源及版本，或选择可用项。</small>}
    </Field>}
    {entries.map(([name,schema])=><Field key={name} label={name==="reasoning_effort"?"推理强度":name}>
      <select value={String(binding.options?.[name]??"")} onChange={e=>option(name,e.target.value)}>
        <option value="">默认</option>
        {schema.enum?.map(v=><option key={v} value={v}>{v}</option>)}
      </select>
    </Field>)}
    {memory&&<label className="inline">
      <input type="checkbox" checked={binding.options?.write===true} onChange={e=>option("write",e.target.checked)}/>
      允许正式工作写入记忆
    </label>}
    {mcp&&<ToolScope key={key(binding)} allowed={options.tools?.enum??[]}
      selected={Array.isArray(binding.options?.tools)?binding.options.tools.filter((t):t is string=>typeof t==="string"):undefined}
      change={tools=>option("tools",tools)}/>}
    {!legacy&&invalid&&<div className="notice">已有参数与资源配置不兼容。<button type="button" onClick={()=>change({...binding,options:undefined})}>重置参数</button></div>}
  </>;
}

function ToolScope({allowed,selected,change}:{allowed:string[];selected?:string[];change:(tools?:string[])=>void}){
  const subset=selected!==undefined;
  return <div className="tool-scope">
    <label className="inline"><input type="checkbox" checked={subset} onChange={e=>change(e.target.checked?[]:undefined)}/>仅允许指定工具</label>
    {!subset?<small>使用此服务已授权的工具。</small>:<>
      {allowed.length?allowed.map(tool=><label className="inline" key={tool}>
        <input type="checkbox" checked={selected.includes(tool)}
          onChange={e=>change(e.target.checked?[...selected,tool]:selected.filter(t=>t!==tool))}/>{tool}
      </label>):<Field label="工具名称">
        <textarea rows={3} placeholder="每行一个已授权的工具名" defaultValue={selected.join("\n")}
          onChange={e=>change([...new Set(e.target.value.split(/[，,\s]+/).filter(Boolean))])}/>
      </Field>}
      {!selected.length&&<small className="danger">请至少指定一个工具。</small>}
    </>}
  </div>;
}

export function ResourceGuidance({kind}:{kind:"models"|"environments"}){
  const identity=useOperator().data;
  if(identity?.protocol!==2)return null;
  const label=kind==="models"?"模型":"执行环境";
  return <p className="notice">{identity.can_manage?<a href={"#/settings/"+kind}>前往配置{label} →</a>:"没有可用的"+label+"，请联系管理员。"}</p>;
}
