"use client";

import { Save } from "lucide-react";
import { useState } from "react";
import { Badge, Banner, Field, Section, useSave } from "./components";
import { CodexAccount } from "./codex-account";
import { canUseChatGPT, useOperator, type ModelAuth } from "./data";
import type { Catalog, CodexSettings, Provider } from "./settings-data";

export function codexProvider(catalog:Catalog,p:Provider){
  const credential=catalog.credentials.find(c=>c.ref===p.credential_ref);
  if(!p.enabled||!credential?.enabled||!credential.configured||credential.pending_operation||
    credential.purpose!=="model"||credential.source==="dsh"||credential.endpoint!==p.endpoint)return false;
  try{return new URL(p.endpoint).hostname.replace(/\.$/,"")!=="api.deepseek.com";}
  catch{return false;}
}

type Draft={revision:number;auth_mode:ModelAuth|"";provider_ref?:string};

function PreviousLogin(){
  const {save,pending,error}=useSave();
  const [done,setDone]=useState(false);
  return <details>
    <summary>管理我保留的 ChatGPT 登录</summary>
    <p className="muted">仅退出当前管理员本人的 ChatGPT 登录，不影响系统认证或其他用户。</p>
    <button type="button" disabled={pending||done} onClick={async()=>{
      if(!window.confirm("退出我在 Frigate 中保留的 ChatGPT 登录？"))return;
      const result=await save<{status:string}>("/settings/codex/logout","POST",{});
      if(result?.status==="signed_out")setDone(true);
    }}>{done?"本人账号已退出":"退出我的 ChatGPT 登录"}</button>
    <Banner text={error}/>
  </details>;
}

export function CodexSettingsPanel({catalog,onSignedIn}:{catalog:Catalog;onSignedIn:(ready:boolean)=>void}){
  const operator=useOperator().data;
  const settings=catalog.runtime.codex;
  const personal=canUseChatGPT(operator);
  const {save,pending,error,setError}=useSave();
  const [draft,setDraft]=useState<Draft>();
  const [saved,setSaved]=useState<number>();
  if(!settings)return personal?<CodexAccount onSignedIn={onSignedIn}/>:null;
  const value=draft??settings;
  const mode=value.auth_mode;
  const stale=!!draft&&draft.revision!==settings.revision;
  const team=mode==="api_key";
  const reclaim=settings.auth_mode==="chatgpt"&&!settings.owner_active;
  const mine=settings.owned_by_me&&settings.owner_active;
  const legacy=!settings.auth_mode&&catalog.models.some(m=>m.auth_mode==="chatgpt");
  const eligible=catalog.providers.filter(p=>codexProvider(catalog,p));
  const valid=team?eligible.some(p=>p.ref===value.provider_ref):mode==="chatgpt"&&personal;
  const changed=settings.auth_mode!==mode||(team&&settings.provider_ref!==value.provider_ref)||reclaim;
  function update(next?:Draft){
    setSaved(undefined);setError("");setDraft(next);
  }
  return <>
    <Section className="codex-settings" title="Codex 认证" action={<Badge>{settings.auth_mode==="chatgpt"?"个人 ChatGPT":settings.auth_mode==="api_key"?"团队 API Key":"尚未设置"}</Badge>}>
      <p className="muted">全部 Codex Agent 共用此设置。{!settings.auth_mode&&"首次保存前，旧模型仍使用原有认证。"}</p>
      {settings.auth_mode==="chatgpt"&&<p className="notice">
        {mine?"订阅所属管理员 · "+(operator?.name||operator?.username||"当前账号"):
          reclaim?"原管理员授权已失效，请重新保存认证配置。":"此订阅属于其他管理员，仅本人可使用或更改认证。"}
      </p>}
      <form onSubmit={async e=>{
        e.preventDefault();
        if(!settings.can_edit||!changed||stale||pending||!valid)return;
        const next=await save<CodexSettings>("/settings/codex","PUT",{
          expected_revision:value.revision,auth_mode:mode,provider_ref:team?value.provider_ref:undefined,
        });
        if(next){setDraft(undefined);setSaved(next.revision);}
      }}>
        <Field label="认证方式">
          <select value={mode} disabled={pending||!settings.can_edit} onChange={e=>update({...value,auth_mode:e.target.value as ModelAuth})}>
            {!settings.auth_mode&&<option value="" disabled>选择 Codex 认证方式</option>}
            <option value="chatgpt" disabled={!personal}>个人 ChatGPT{!personal&&" · 需个人管理员"}</option>
            <option value="api_key">团队 API Key</option>
          </select>
        </Field>
        {team&&<>
          <Field label="Codex 提供方">
            <select required value={value.provider_ref??""} disabled={pending||!settings.can_edit} onChange={e=>update({...value,provider_ref:e.target.value})}>
              <option value="">选择已登记的提供方</option>
              {value.provider_ref&&!catalog.providers.some(p=>p.ref===value.provider_ref)&&<option disabled value={value.provider_ref}>{value.provider_ref} · 不可用</option>}
              {catalog.providers.map(p=><option key={p.ref} value={p.ref} disabled={!eligible.includes(p)}>{p.name}{!eligible.includes(p)&&" · 不可用"}</option>)}
            </select>
          </Field>
          <p className="muted">请选择支持 Responses API 的服务，使用部署环境或 Frigate 管理的密钥。<a href="#/settings/models">管理提供方</a></p>
        </>}
        {mode==="chatgpt"&&<p className="muted">{!mine&&settings.can_edit&&"保存后，当前管理员将成为订阅使用人。"}定时计划须由本人保存，Webhook 须由本人启用独立密钥验证。仅将密钥交给可信系统。</p>}
        {!personal&&<p className="muted">如需个人订阅，请先<a href="#/settings/people">开启权限管理</a>并以个人管理员身份登录。</p>}
        {changed&&mode&&settings.can_edit&&<p className="notice">
          切换后请新建 Codex 会话并重新分配已有工作，Agent 无需重新发布。
          {team&&(mine||legacy)&&"切换到 API Key 会保留 ChatGPT 登录，可随时单独退出。"}
        </p>}
        <Banner text={error||(stale?"Codex 配置已更新，请重新读取后再保存。":"")}/>
        {settings.can_edit&&<div className="actions">
          <button className="primary" disabled={!valid||pending||stale||!changed}><Save size={15}/>{reclaim&&!team?"接管并保存":"保存 Codex 认证"}</button>
          {draft&&<button type="button" disabled={pending} onClick={()=>update()}>重新读取</button>}
          {saved===settings.revision&&<span className="status-success" role="status">已保存 Codex 认证</span>}
        </div>}
      </form>
      {personal&&settings.auth_mode&&!mine&&!changed&&<PreviousLogin key={operator?.id}/>}
    </Section>
    {personal&&!team&&(mine||!settings.auth_mode&&settings.can_edit&&(legacy||mode==="chatgpt"))&&
      <CodexAccount key={operator?.id} onSignedIn={onSignedIn}/>}
  </>;
}
