import type { Engine, ModelAuth, OptionsSchema } from "./data";

export type Check = {
  id:string;
  engine?:Engine;
  status:"pending"|"running"|"passed"|"failed"|"stale";
  checked_at?:string;
  message?:string;
  code?:string;
  versions?:Record<string,string>;
  capabilities?:string[];
};

type Checks={last_check?:Check;codex_last_check?:Check};
export const checkFor=(item:Checks,engine:Engine)=>engine==="codex"?item.codex_last_check:item.last_check;

export type CodexSettings={
  revision:number;
  auth_mode:ModelAuth|"";
  provider_ref?:string;
  owned_by_me:boolean;
  owner_active:boolean;
  can_edit:boolean;
};

export type RuntimeSettings = Checks & {
  revision:number;
  codex?:CodexSettings;
  protocol:number;
  profile_ref:string;
  profiles?:string[];
  default_model_ref:string;
  default_environment_ref:string;
  concurrency:number;
  timeout_seconds:number;
  max_concurrency:number;
  max_timeout_seconds:number;
  managed_credentials:boolean;
  credential_sources?:{source:"environment"|"dsh";source_ref:string}[];
  endpoints?:string[];
  roots?:string[];
};

type Entry = Checks & {
  ref:string;
  name:string;
  revision:number;
  enabled:boolean;
};
export type Provider = Entry & {
  endpoint:string;
  credential_ref:string;
};
export type Model = Entry & {
  engine?:Engine|"";
  provider_ref?:string;
  auth_mode?:ModelAuth;
  model_id:string;
  options_schema?:OptionsSchema;
};
export type Environment = Entry & {
  kind:"local"|"remote";
  workspace_ref:string;
  root:string;
  cwd?:string;
  default_directory:string;
  access:"read"|"write";
  capacity:number;
  scope:"all"|"admin";
};
export type Credential = Entry & {
  purpose:"model"|"mcp"|"ssh";
  source:"managed"|"environment"|"dsh";
  source_ref?:string;
  endpoint?:string;
  configured:boolean;
  writable:boolean;
  rotated_at?:string;
  reference_count:number;
  pending_operation?:string;
};
export type Operation = {
  operation_id:string;
  ref:string;
  status:"pending"|"completed"|"failed"|"unknown";
  revision:number;
  created_at:string;
  message?:string;
};
export type Catalog = {
  runtime:RuntimeSettings;
  models:Model[];
  providers:Provider[];
  environments:Environment[];
  credentials:Credential[];
};
export type EditTarget =
  | {kind:"providers";item?:Provider}
  | {kind:"models";item?:Model;engine:Engine}
  | {kind:"environments";item?:Environment}
  | {kind:"credentials";item?:undefined}
  | {kind:"rotate";item:Credential};

export const sourceNames={managed:"由 Frigate 管理",environment:"部署环境",dsh:"DSH 存储"};
export const purposes={model:"模型",ssh:"SSH",mcp:"MCP"};
export const checkNames={pending:"等待检查",running:"检查中",passed:"验证通过",failed:"检查失败",stale:"已过期"};
export const checking=(check?:Check)=>check?.status==="pending"||check?.status==="running";
export const entityPath=(kind:string,ref:string)=>"/settings/"+kind+"/"+encodeURIComponent(ref);
