"use client";
import { Plus } from "lucide-react";
import { Field, Banner, Section } from "./components";
import { Priority, StatusIcon } from "./visuals";
import { available, EnvironmentSelect, ResourceGuidance } from "./resources";
import { priorities, Reference, Resource, states, Status, useOperator, usePage, Work } from "./data";

export type Choice={id:string;type:"agent"|"team";name:string;avatar?:string};
export type WorkValues = Pick<Work,"title"|"description"|"acceptance_criteria"|"status"|"priority"|"assignee_id"|"assignee_type"|"environment_ref"|"directory"> & {inputs:Reference[]};
const stateOptions=Object.entries(states) as [Status,string][];
const priorityOptions=Object.entries(priorities);
export function assigneeKey(type:string,id:string){return id?`${type}:${id}`:"";}
function AssigneeSelect({value,choices,change}:{value:string;choices:Choice[];change:(v:string)=>void}){
  return <Field label="负责人"><select value={value} onChange={e=>change(e.target.value)}>
    <option value="">未分配</option>
    {value&&!choices.some(c=>assigneeKey(c.type,c.id)===value)&&<option value={value} disabled>原负责人不可用，请重新选择</option>}
    {(["agent","team"] as const).map(type=><optgroup key={type} label={type==="agent"?"Agents":"Teams"}>
      {choices.filter(c=>c.type===type).map(c=><option key={c.id} value={assigneeKey(c.type,c.id)}>{c.name}</option>)}
    </optgroup>)}
  </select></Field>;
}
export function ReferenceForm({reference:r,onChange,remove}:{reference:Reference;onChange:(r:Reference)=>void;remove?:()=>void}){
  return <div className="resource"><div className="two">
    <Field label="类型"><select value={r.kind} onChange={e=>onChange({...r,kind:e.target.value})}>
      {Object.entries(referenceNames).map(([k,v])=><option key={k} value={k}>{v}</option>)}
    </select></Field>
    <Field label="名称"><input value={r.name} onChange={e=>onChange({...r,name:e.target.value})}/></Field>
    </div>
    <Field label="内容或引用"><textarea required rows={2} value={r.content_or_ref} onChange={e=>onChange({...r,content_or_ref:e.target.value})}/></Field>
    {remove&&<button type="button" onClick={remove}>移除</button>}
  </div>;
}
export const referenceNames:Record<string,string>={text:"文本",link:"链接",file:"文件引用",directory:"目录",report:"报告",build:"构建产物",commit:"提交",test:"测试结果",document:"文档"};

type WorkFields = {work:WorkValues;change:(v:Partial<WorkValues>)=>void;scheduled?:boolean};

export function WorkContent({work,change,scheduled}:WorkFields){
  return <>
        <Section title="工作内容">
          <Field label="标题"><input required placeholder="要完成什么工作？" value={work.title} onChange={e=>change({title:e.target.value})}/></Field>
          <Field label="要求"><textarea required={scheduled} rows={7} placeholder="补充背景、具体要求和注意事项" value={work.description} onChange={e=>change({description:e.target.value})}/></Field>
          <Field label="验收标准"><textarea rows={4} placeholder="说明如何验收交付结果" value={work.acceptance_criteria} onChange={e=>change({acceptance_criteria:e.target.value})}/></Field>
        </Section>
        <Section title="输入与资料">
          {work.inputs.map((x,i)=><ReferenceForm key={i} reference={x} onChange={v=>change({inputs:work.inputs.map((y,j)=>i===j?v:y)})} remove={()=>change({inputs:work.inputs.filter((_,j)=>i!==j)})}/>)}
          <button type="button" onClick={()=>change({inputs:[...work.inputs,{kind:"text",name:"",content_or_ref:""}]})}><Plus size={15}/>添加资料</button>
        </Section>
  </>;
}

export function Assignment({work,change,choices,scheduled,initial,parent,inherit,setInherit}:WorkFields & {
  choices:Choice[];initial?:Work;parent?:string;inherit?:boolean;setInherit?:(v:boolean)=>void;
}){
  const managed=useOperator().data?.protocol===2;
  const resources=usePage<Resource>("/agent-resources?kind=execution",managed);
  return <>
          <AssigneeSelect value={assigneeKey(work.assignee_type,work.assignee_id)} choices={choices} change={v=>{const [type,id]=v.split(":");change({assignee_type:type,assignee_id:id??""});}}/>
          {!scheduled&&<Field label="状态"><span className="status-picker form-picker"><StatusIcon tone={work.status}/><select value={work.status} onChange={e=>change({status:e.target.value as Status})}>{stateOptions.map(([key,label])=><option key={key} value={key}>{label}</option>)}</select></span></Field>}
          <Field label="优先级"><span className="status-picker form-picker"><Priority value={work.priority} compact/><select value={work.priority} onChange={e=>change({priority:e.target.value})}>{priorityOptions.map(([key,label])=><option key={key} value={key}>{label}</option>)}</select></span></Field>
          {managed&&<div className="work-environment">
            {parent&&<label className="inline"><input type="checkbox" checked={inherit} onChange={e=>{
              setInherit?.(e.target.checked);change({environment_ref:"",directory:""});
            }}/>继承父 Work 的环境设置</label>}
            {!inherit&&<EnvironmentSelect resources={resources.data??[]} target={work.environment_ref} directory={work.directory}
              empty="跟随 Agent" change={(environment_ref,directory)=>change({environment_ref,directory})}/>}
            {resources.data&&!resources.data.some(available)&&<ResourceGuidance kind="environments"/>}
            <Banner text={resources.error?.message}/>
            {!inherit&&(work.environment_ref||work.directory)&&work.assignee_type==="team"&&<p className="muted">此设置将应用于队长与成员。请在派发前核对每个目标。</p>}
            {initial?.owner_binding_id&&(initial.environment_ref!==work.environment_ref||initial.directory!==work.directory)&&
              <p className="notice">修改环境会创建新的执行绑定，已有执行和旧讨论保留原配置。</p>}
          </div>}
  </>;
}
