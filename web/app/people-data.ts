"use client";

import { useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, APIError, requestKey, type Role } from "./data";

export type Person = {
  id:string; name:string; username:string; role:Role; source:"local"|"gateway";
  status:"pending"|"active"|"disabled"; created_at:string; last_login_at?:string; revision:number;
};
export type Audit = {
  id:string; created_at:string; actor:string; actor_name:string; action:string; target:string;
  target_name:string; before:string; after:string; result:string; request_id:string;
};
export type GatewayUser = {username:string;role:Role;old_role:string};
export type AccessPreview = {
  revision:number; impact:string; automations?:string[]; gateway_users?:GatewayUser[];
  runs?:{id:string;status:string;work_id?:string;purpose:string}[];
};
export type PersonResult = {person:Person;temporary_password?:string};
export const roles={viewer:"查看者",developer:"开发者",admin:"管理员"};
export const statuses={active:"正常",pending:"待激活",disabled:"已停用"};
export const sources={local:"本地",gateway:"网关"};
export const roleDetails={
  viewer:"可浏览和复制工作台的业务内容，包括草稿、Prompt 和正式执行日志。",
  developer:"可编辑所有人的 Agent、Team 和 Work，发布版本，发起执行，管理定时计划和 Webhook。",
  admin:"拥有开发者权限，还可管理人员、系统配置及凭据，审批工具调用并核对异常执行。",
};
export function newPasswordError(password:string,confirmation:string) {
  if(password!==confirmation)return "两次输入的密码不一致";
  const size=new TextEncoder().encode(password).byteLength;
  if(size<8||size>72)return "密码长度需为 8 至 72 字节";
  return "";
}

// Signed-in changes and bootstrap requests can set cookies or return a secret.
// Do not persist these responses in the query cache or replay them automatically.
export function usePeopleRequest(){
  const client=useQueryClient();
  const busy=useRef(false);
  const key=useRef<string|undefined>(undefined);
  const [pending,setPending]=useState(false);
  const [error,setError]=useState("");
  const [conflict,setConflict]=useState(false);
  function changed(){
    if(!busy.current)key.current=undefined;
  }
  async function submit<T>(path:string,payload:object):Promise<T|undefined>{
    if(busy.current)return;
    busy.current=true;
    setPending(true);setError("");setConflict(false);
    try{
      key.current??=requestKey();
      const result=await api<T>(path,"POST",payload,key.current);
      key.current=undefined;
      return result;
    }catch(e){
      if(e instanceof APIError && e.status<500){
        key.current=undefined;
        setError(e.message);
        if(e.status===409){
          setConflict(true);
          void client.invalidateQueries({queryKey:["workspace","default"]});
        }
      }else{
        setError("未收到确认，请核对当前状态后重试，或重新签发遗失的临时密码。");
        void client.invalidateQueries({queryKey:["workspace","default"]});
      }
    }finally{
      busy.current=false;setPending(false);
    }
  }
  return {submit,changed,pending,error,setError,conflict};
}
