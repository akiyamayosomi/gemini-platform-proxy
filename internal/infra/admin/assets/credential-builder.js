(function(root){
 'use strict';
 const LIMIT=64*1024-64,STORAGE_KEY='gpp-credential-builder',PREF_KEY=STORAGE_KEY+'.remember';
 const B64URL_ALPHABET='ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';
 const ByteArray=typeof TextEncoder!=='undefined'?new TextEncoder().encode('').constructor:Uint8Array;
 const clean=value=>typeof value==='string'?value.trim():'';
 const isLoopbackHost=host=>{const h=String(host||'').toLowerCase();return h==='localhost'||h==='127.0.0.1'||h==='[::1]'||h==='::1';};
 let fallbackServerURL='',fallbackPublicKey='';
 function formatGoogleKeyMask(rawKey){
  const s=String(rawKey||'').trim();
  if(!s)return '';
  const chars=Array.from(s),dots='•'.repeat(20);
  if(chars.length>=12)return chars.slice(0,6).join('')+dots+chars.slice(-4).join('');
  if(chars.length>=6)return chars.slice(0,2).join('')+dots+chars.slice(-2).join('');
  return dots;
 }
 function readRawGoogleKey(input){
  if(!input)return '';
  const ds=input.dataset;
  const val=String(input.value||'');
  if(ds&&ds.masked==='1'&&val===formatGoogleKeyMask(ds.rawKey||'')){
   return String(ds.rawKey||'').trim();
  }
  if(ds&&!val.includes('•')&&!val.includes('·')){
   ds.rawKey=val.trim();
  }
  return val.trim();
 }
 function encodeBase64Url(bytes){
  let out='';
  for(let i=0;i<bytes.length;i+=3){
   const b0=bytes[i],b1=i+1<bytes.length?bytes[i+1]:0,b2=i+2<bytes.length?bytes[i+2]:0;
   const n=(b0<<16)|(b1<<8)|b2;
   out+=B64URL_ALPHABET[(n>>>18)&63]+B64URL_ALPHABET[(n>>>12)&63];
   if(i+1<bytes.length)out+=B64URL_ALPHABET[(n>>>6)&63];
   if(i+2<bytes.length)out+=B64URL_ALPHABET[n&63];
  }
  return out;
 }
 function decodeBase64Url(str){
  if(typeof str!=='string'||!str.length||str.length%4===1||!/^[A-Za-z0-9_-]+$/.test(str))return null;
  const outLen=Math.floor(str.length*3/4),out=new ByteArray(outLen);
  let p=0;
  for(let i=0;i<str.length;i+=4){
   const c0=B64URL_ALPHABET.indexOf(str[i]),c1=B64URL_ALPHABET.indexOf(str[i+1]);
   const c2=i+2<str.length?B64URL_ALPHABET.indexOf(str[i+2]):0;
   const c3=i+3<str.length?B64URL_ALPHABET.indexOf(str[i+3]):0;
   const n=(c0<<18)|(c1<<12)|(c2<<6)|c3;
   out[p++]=(n>>>16)&255;
   if(i+2<str.length)out[p++]=(n>>>8)&255;
   if(i+3<str.length)out[p++]=n&255;
  }
  return encodeBase64Url(out)===str?out:null;
 }
 function resolveCrypto(){
  if(root&&'crypto' in root)return root.crypto;
  if(typeof crypto!=='undefined')return crypto;
  if(typeof globalThis!=='undefined'&&globalThis.crypto)return globalThis.crypto;
  return null;
 }
 function parseServerPublicKey(publicKeyStr){
  const trimmed=clean(publicKeyStr);
  if(!trimmed.startsWith('vpub1.'))throw Error('请填写有效的服务加密公钥（以 vpub1. 开头）');
  const serverPubBytes=decodeBase64Url(trimmed.slice(6));
  if(!serverPubBytes||serverPubBytes.length!==65||serverPubBytes[0]!==0x04){
   throw Error('请填写有效的服务加密公钥（以 vpub1. 开头）');
  }
  return serverPubBytes;
 }
 async function sealAccounts(publicKeyStr,accounts){
  const serverPubBytes=parseServerPublicKey(publicKeyStr);
  const cryptoObj=resolveCrypto();
  if(!cryptoObj||!cryptoObj.subtle||typeof cryptoObj.getRandomValues!=='function'){
   throw Error('当前浏览器环境未启用安全加密接口（Web Crypto），请使用 HTTPS 或 localhost / 127.0.0.1 访问配置页面');
  }
  let serverPubKey;
  try{
   serverPubKey=await cryptoObj.subtle.importKey('raw',serverPubBytes,{name:'ECDH',namedCurve:'P-256'},false,[]);
  }catch(_){
   throw Error('服务加密公钥无效，请核对是否完整复制了 vpub1. 公钥');
  }
  const ephKeyPair=await cryptoObj.subtle.generateKey({name:'ECDH',namedCurve:'P-256'},true,['deriveBits']);
  const ephPubBytes=new ByteArray(await cryptoObj.subtle.exportKey('raw',ephKeyPair.publicKey));
  let sharedBits;
  try{
   sharedBits=await cryptoObj.subtle.deriveBits({name:'ECDH',public:serverPubKey},ephKeyPair.privateKey,256);
  }catch(_){
   throw Error('服务加密公钥无效，请核对是否完整复制了 vpub1. 公钥');
  }
  const salt=new ByteArray(130);
  salt.set(ephPubBytes,0);
  salt.set(serverPubBytes,65);
  const encoder=new TextEncoder();
  const info=encoder.encode('gemini-platform-proxy-vxe1');
  const hkdfKey=await cryptoObj.subtle.importKey('raw',sharedBits,'HKDF',false,['deriveKey']);
  const aesKey=await cryptoObj.subtle.deriveKey(
   {name:'HKDF',hash:'SHA-256',salt,info},
   hkdfKey,
   {name:'AES-GCM',length:256},
   false,
   ['encrypt']
  );
  const iv=cryptoObj.getRandomValues(new ByteArray(12));
  const aad=encoder.encode('vxe1');
  const plaintext=encoder.encode(JSON.stringify({v:1,accounts}));
  const ciphertextWithTag=new ByteArray(await cryptoObj.subtle.encrypt(
   {name:'AES-GCM',iv,additionalData:aad,tagLength:128},
   aesKey,
   plaintext
  ));
  const packet=new ByteArray(65+12+ciphertextWithTag.length);
  packet.set(ephPubBytes,0);
  packet.set(iv,65);
  packet.set(ciphertextWithTag,77);
  return 'vxe1.'+encodeBase64Url(packet);
 }
 function isMisplacedKeyInProjectID(projectId){
  const trimmed=clean(projectId);
  if(!trimmed)return false;
  if(trimmed.startsWith('AIza'))return true;
  const lower=trimmed.toLowerCase();
  return lower.startsWith('aq.')
   ||lower.startsWith('vxe1.')
   ||lower.startsWith('vpub1.')
   ||lower.startsWith('vpriv1.')
   ||lower.startsWith('vx1.')
   ||lower.startsWith('sk-');
 }
 function parseBatchAccountsText(text){
  const lines=String(text??'').split(/\r\n?|\n/);
  const seen=new Set(),accounts=[];
  for(const [idx,rawLine] of lines.entries()){
   if(!clean(rawLine))continue;
   const lineNo=idx+1;
   const commaMatch=/[,，]/.exec(rawLine);
   if(!commaMatch)throw Error(`第 ${lineNo} 行格式无效，请使用 project_id,key 格式`);
   const project_id=clean(rawLine.slice(0,commaMatch.index));
   const key=clean(rawLine.slice(commaMatch.index+1));
   if(!project_id||!key)throw Error(`第 ${lineNo} 行格式无效，请使用 project_id,key 格式`);
   if(isMisplacedKeyInProjectID(project_id)){
    throw Object.assign(Error(`第 ${lineNo} 行疑似将 Key 和 Project ID 填反了，请将 Project ID 放在逗号左侧`),{code:'PROJECT_ID_IS_KEY',line:lineNo});
   }
   if(!/^[A-Za-z0-9][A-Za-z0-9._:-]*$/.test(project_id)){
    throw Error(`第 ${lineNo} 行项目 ID 格式无效，请检查 Project ID`);
   }
   if(key.includes('•')||key.includes('·')){
    throw Error(`第 ${lineNo} 行 Key 包含掩码占位符，请清空后重新粘贴完整 Google API Key`);
   }
   if(/[^\x21-\x7e]/.test(key)){
    throw Error(`第 ${lineNo} 行 Key 包含空格或非法字符，请检查密钥`);
   }
   const identity=JSON.stringify([project_id,key]);
   if(!seen.has(identity)){
    seen.add(identity);
    accounts.push({project_id,key});
   }
  }
  if(!accounts.length)throw Error('请至少输入一行 project_id,key 格式的项目凭据');
  return accounts;
 }
 function normalizeState(input){
  if(!input||typeof input!=='object'||Array.isArray(input))throw Error('配置文件必须是 JSON 对象');
  if(input.version!==undefined&&input.version!==1)throw Error('不支持此配置文件版本');
  if(input.mode!==undefined&&!['yes','no'].includes(input.mode))throw Error('请求调整必须为 yes 或 no');
  if(input.accounts!==undefined&&!Array.isArray(input.accounts))throw Error('项目组必须为数组');
  const rawFormat=clean(input.format).toLowerCase();
  if(rawFormat&&!['gemini','openai'].includes(rawFormat))throw Error('连接格式仅支持 gemini 或 openai');
  const format=rawFormat||'gemini';
  const rawPriority=clean(input.priority).toLowerCase();
  if(rawPriority&&!['yes','no'].includes(rawPriority))throw Error('Shared Priority 选项必须为 yes 或 no');
  const priority=rawPriority||'yes';
  const storedThinking=clean(input.thinking).toLowerCase(),thinking=storedThinking==='0'?'':storedThinking;
  if(thinking&&!['minimal','low','medium','high','xhigh'].includes(thinking))throw Error('思考等级仅支持 minimal、low、medium、high、xhigh');
  const queue_seconds=clean(input.queue_seconds);
  if(queue_seconds&&(!/^[0-9]+$/.test(queue_seconds)||Number(queue_seconds)>9223372036))throw Error('排队超时须为有效的非负整数秒');
  const rawPub=input.public_key!==undefined?input.public_key:input.access_key;
  return {
   ...(thinking?{thinking}:{}),
   ...(queue_seconds?{queue_seconds}:{}),
   version:1,
   server:clean(input.server),
   mode:input.mode||'yes',
   format,
   priority,
   public_key:clean(rawPub),
   accounts:(input.accounts||[]).map(a=>({project_id:clean(a?.project_id),key:clean(a?.key)}))
  };
 }
 function validateEntries(rawAccounts){
  if(!Array.isArray(rawAccounts)||!rawAccounts.length)throw Error('至少填写一组 Google API Key 项目凭据');
  const entries=rawAccounts.map(a=>({project_id:clean(a?.project_id),key:clean(a?.key)}));
  const misplacedKeys=entries.flatMap((a,i)=>isMisplacedKeyInProjectID(a.project_id)?[i+1]:[]);
  if(misplacedKeys.length)throw Object.assign(Error([
   '请检查是否把 Project ID 和 Key 填反了。',
   `第 ${misplacedKeys.join('、')} 组的 Project ID 看起来填成了 Google API Key。`,
   'Project ID 应填写项目名称或数字编号；Google API Key 请填写在右侧的 Key 输入框中。',
   '请修正后重新生成接入配置。'
  ].join('\n')),{code:'PROJECT_ID_IS_KEY'});
  const seen=new Set(),accounts=[];
  for(const [i,a] of entries.entries()){
   if(!/^[A-Za-z0-9][A-Za-z0-9._:-]*$/.test(a.project_id))throw Error(`第 ${i+1} 组项目 ID 无效`);
   if(a.key.includes('•')||a.key.includes('·'))throw Error(`第 ${i+1} 组 Key 包含掩码占位符，请清空后重新粘贴完整 Google API Key`);
   if(!a.key||/[^\x21-\x7e]/.test(a.key))throw Error(`第 ${i+1} 组 Google API Key 为空或包含非法字符`);
   const identity=JSON.stringify([a.project_id,a.key]);
   if(!seen.has(identity)){seen.add(identity);accounts.push(a);}
  }
  return accounts;
 }
 async function buildArtifacts(input){
  const mergedInput=(input&&typeof input==='object'&&!Array.isArray(input))
   ?{
    ...input,
    server:input.server!==undefined?input.server:fallbackServerURL,
    public_key:input.public_key!==undefined?input.public_key:(input.access_key!==undefined?input.access_key:fallbackPublicKey),
   }
   :input;
  const state=normalizeState(mergedInput);let server;
  try{server=new URL(state.server);}catch(_){throw Error('服务器地址无效');}
  const isLocalHTTP=server.protocol==='http:'&&isLoopbackHost(server.hostname);
  if(server.protocol!=='https:'&&!isLocalHTTP)throw Error('请使用 HTTPS 服务器地址，避免凭据明文传输');
  if(server.username||server.password||server.search||server.hash||!['','/'].includes(server.pathname))throw Error('服务器地址只填写协议、主机和端口，不含路径、用户名或查询参数');
  parseServerPublicKey(state.public_key);
  const accounts=validateEntries(state.accounts);
  const token=await sealAccounts(state.public_key,accounts);
  if(token.length>LIMIT)throw Error(`凭据包 ${token.length.toLocaleString()} 字符，超过 ${LIMIT.toLocaleString()} 字符的安全上限；请减少项目组`);
  const suffixPath=state.format==='openai'?'/v1':'/v1beta';
  const dynamicSegments=(state.thinking?'/'+state.thinking:'')
   +(state.queue_seconds?'/cs'+Number(state.queue_seconds):'')
   +'/priority-'+state.priority;
  return {
   token,
   url:server.origin+'/express/'+state.mode+dynamicSegments+suffixPath,
   length:token.length,
   groups:accounts.length,
   limit:LIMIT
  };
 }
 function saveDraft(storage,input,remember){
  storage.setItem(PREF_KEY,String(remember));if(remember)storage.setItem(STORAGE_KEY,JSON.stringify(normalizeState(input)));else storage.removeItem(STORAGE_KEY);
 }
 function loadDraft(storage){
  const remember=storage.getItem(PREF_KEY)!=='false';const value=remember?storage.getItem(STORAGE_KEY):null;
  return {remember,state:value?normalizeState(JSON.parse(value)):null};
 }
 function exportDraft(input){return JSON.stringify(normalizeState(input),null,2)+'\n';}
 function importDraft(text){return normalizeState(JSON.parse(text));}
 const api={LIMIT,STORAGE_KEY,PREF_KEY,formatGoogleKeyMask,readRawGoogleKey,validateEntries,encodeBase64Url,decodeBase64Url,parseServerPublicKey,sealAccounts,parseBatchAccountsText,normalizeState,buildArtifacts,saveDraft,loadDraft,exportDraft,importDraft};
 if(typeof module!=='undefined'&&module.exports)module.exports=api;
 root.CredentialBuilder=api;
 if(typeof document==='undefined')return;
 const $=id=>document.getElementById(id);
 function applyAppearanceSliders(style,appearance){
  if(!style||typeof style.setProperty!=='function'||!appearance||typeof appearance!=='object')return;
  if(typeof applySharedAppearanceVars==='function'){
   applySharedAppearanceVars(style,appearance);
   return;
  }
  const pickNum=(raw,fb)=>{if(raw===undefined||raw===null||raw==='')return fb;const n=Number(raw);return Number.isFinite(n)?n:fb;};
  const veil=pickNum(appearance.veil_opacity ?? 67,67);
  style.setProperty('--veil-alpha',String(Math.round(Math.min(90,Math.max(0,veil))*100)/10000));
  const card=pickNum(appearance.card_opacity ?? 67,67);
  style.setProperty('--card-alpha',String(Math.round(Math.min(95,Math.max(10,card))*100)/10000));
  const blur=pickNum(appearance.glass_blur ?? 0,0);
  style.setProperty('--glass-blur',Math.round(Math.min(40,Math.max(0,blur)))+'px');
  const bgBright=Number(appearance.bg_brightness);
  if(appearance.bg_brightness!==undefined&&appearance.bg_brightness!==null&&appearance.bg_brightness!==''&&Number.isFinite(bgBright)){
   style.setProperty('--bg-brightness',String(Math.round(Math.min(150,Math.max(20,bgBright))*100)/10000));
  }
  const bgSat=Number(appearance.bg_saturate);
  if(appearance.bg_saturate!==undefined&&appearance.bg_saturate!==null&&appearance.bg_saturate!==''&&Number.isFinite(bgSat)){
   style.setProperty('--bg-saturate',String(Math.round(Math.min(180,Math.max(0,bgSat))*100)/10000));
  }
  const bgBlur=Number(appearance.bg_blur);
  const hasBgBlur=appearance.bg_blur!==undefined&&appearance.bg_blur!==null&&appearance.bg_blur!==''&&Number.isFinite(bgBlur);
  const effBgBlur=hasBgBlur?Math.round(Math.min(24,Math.max(0,bgBlur))):0;
  if(hasBgBlur){
   style.setProperty('--bg-blur',effBgBlur+'px');
  }
  const bgZoom=Number(appearance.bg_zoom);
  const hasBgZoom=appearance.bg_zoom!==undefined&&appearance.bg_zoom!==null&&appearance.bg_zoom!==''&&Number.isFinite(bgZoom);
  const effBgZoom=hasBgZoom?Math.round(Math.min(250,Math.max(50,bgZoom))):100;
  if(hasBgZoom){
   style.setProperty('--bg-zoom',String(effBgZoom/100));
  }
  if(hasBgBlur||hasBgZoom){
   style.setProperty('--bg-scale',((effBgZoom/100)*(effBgBlur>0?1.03:1)).toFixed(4));
  }
  const bgOffsetX=Number(appearance.bg_offset_x);
  if(appearance.bg_offset_x!==undefined&&appearance.bg_offset_x!==null&&appearance.bg_offset_x!==''&&Number.isFinite(bgOffsetX)){
   style.setProperty('--bg-offset-x',Math.round(Math.min(50,Math.max(-50,bgOffsetX)))+'%');
  }
  const bgOffsetY=Number(appearance.bg_offset_y);
  if(appearance.bg_offset_y!==undefined&&appearance.bg_offset_y!==null&&appearance.bg_offset_y!==''&&Number.isFinite(bgOffsetY)){
   style.setProperty('--bg-offset-y',Math.round(Math.min(50,Math.max(-50,bgOffsetY)))+'%');
  }
  const radius=pickNum(appearance.card_radius ?? 16,16);
  style.setProperty('--radius',Math.round(Math.min(28,Math.max(8,radius)))+'px');
  if(appearance.bg_size==='cover'||appearance.bg_size==='contain'){
   style.setProperty('--bg-size',appearance.bg_size);
  }
  const posX=(appearance.bg_position_x==='left'||appearance.bg_position_x==='center'||appearance.bg_position_x==='right')?appearance.bg_position_x:null;
  const posY=(appearance.bg_position==='top'||appearance.bg_position==='center'||appearance.bg_position==='bottom')?appearance.bg_position:null;
  if(posX)style.setProperty('--bg-pos-x',posX);
  if(posY)style.setProperty('--bg-pos-y',posY);
  if(posX||posY){
   style.setProperty('--bg-pos',(posX||'center')+' '+(posY||'center'));
  }
 }
 function readPublicAppearance(){
  try{
   const el=$('publicAppearance');
   if(el&&typeof el.textContent==='string'&&el.textContent.trim()){
    const parsed=JSON.parse(el.textContent);
    if(parsed&&typeof parsed==='object')return parsed;
   }
  }catch(_){}
  if(typeof currentAppearanceSettings==='object'&&currentAppearanceSettings)return currentAppearanceSettings;
  return {};
 }
 const pageConfig=readPublicAppearance();
 if(document.documentElement&&document.documentElement.style){
  applyAppearanceSliders(document.documentElement.style,pageConfig);
 }
 const statusPageEnabled=pageConfig.status_page_enabled!==false;
 const nicknameBindingEnabled=pageConfig.nickname_binding_enabled!==false;
 const defaultServerURL=clean(pageConfig.default_server_url)||(typeof window!=='undefined'&&window.location&&window.location.origin)||'';
 const legacyPrefillKey=clean(pageConfig.default_access_key);
 const defaultPublicKey=clean(pageConfig.public_key)||(legacyPrefillKey.startsWith('vpub1.')?legacyPrefillKey:'');
 fallbackServerURL=defaultServerURL;
 fallbackPublicKey=defaultPublicKey;
 let activeServerURL=defaultServerURL,activePublicKey=defaultPublicKey;
 if(!statusPageEnabled){
  const navStatus=$('navStatusLink');
  if(navStatus)navStatus.hidden=true;
  if(typeof document.querySelectorAll==='function'){
   document.querySelectorAll('a[href="/status"]').forEach(el=>{el.hidden=true;});
  }
 }
 const form=$('builder'),rows=$('accounts');
 let rowSeq=0;
 const message=(value,error=false)=>{$('message').textContent=value;$('message').className=error?'error':'';};
 function invalidate(){ $('password').value='';$('proxyURL').value='';$('length').textContent='';$('copyPassword').disabled=true;$('copyURL').disabled=true; }
 function syncGuideByFormat(rawFmt){
  const fmt=clean(rawFmt).toLowerCase()==='openai'?'openai':'gemini';
  const s1=$('stStep1'),s2=$('stStep2'),s3=$('stStep3');
  if(fmt==='openai'){
   if(s1)s1.innerHTML='接口协议选择 <b>自定义 (OpenAI 兼容)</b>';
   if(s2)s2.innerHTML='在 API 端点 URL 填入下方 <b>反向代理地址</b>，在 API 密钥填入下方 <b>代理密码</b>';
   if(s3)s3.innerHTML='点击连接获取模型列表，选择所需模型即可开始调用！';
  }else{
   if(s1)s1.innerHTML='接口协议选择 <b>Google AI Studio（原生 Gemini）</b>';
   if(s2)s2.innerHTML='在客户端反向代理或自定义端点处填入下方 <b>反向代理地址</b> 与 <b>代理密码</b>';
   if(s3)s3.innerHTML='连接并获取模型列表，选择所需模型即可开始调用！';
  }
 }
 function applyGoogleKeyMaskState(input,rawValue){
  if(!input)return;
  const ds=input.dataset||(input.dataset={});
  const realKey=String(rawValue??'');
  const trimmed=realKey.trim();
  if(trimmed!==''&&!trimmed.includes('•')&&!trimmed.includes('·')){
   ds.rawKey=trimmed;
   input.value=formatGoogleKeyMask(trimmed);
   ds.masked='1';
  }else{
   ds.rawKey=realKey;
   input.value=realKey;
   ds.masked='0';
  }
 }
 function bindGoogleKeyMaskEvents(input){
  if(!input||typeof input.addEventListener!=='function')return;
  if(!input.dataset)input.dataset={};
  input.addEventListener('focus',()=>{
   const ds=input.dataset||(input.dataset={});
   if(ds.masked==='1'&&typeof input.select==='function'){
    try{input.select();}catch(_){}
   }
  });
  input.addEventListener('input',()=>{
   const ds=input.dataset||(input.dataset={});
   const val=String(input.value||'');
   if(ds.masked==='1'&&val===formatGoogleKeyMask(ds.rawKey||''))return;
   if(val.trim()===''){
    ds.masked='0';
    ds.rawKey='';
    return;
   }
   ds.masked='0';
   ds.rawKey=(!val.includes('•')&&!val.includes('·'))?val:'';
  });
  input.addEventListener('blur',()=>{
   const ds=input.dataset||(input.dataset={});
   const val=String(input.value||'');
   if(ds.masked==='1'&&val===formatGoogleKeyMask(ds.rawKey||''))return;
   const realKey=readRawGoogleKey(input);
   applyGoogleKeyMaskState(input,realKey);
  });
 }
 function addRow(account={}){
  const uid=++rowSeq,pid='credProj_'+uid,kid='credKey_'+uid;
  const row=document.createElement('div');row.className='row';
  row.innerHTML=`<div><label for="${pid}">Project ID</label><input id="${pid}" class="project" autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false" placeholder="项目 ID 或数字编号"></div><div><label for="${kid}">Google API Key</label><input id="${kid}" class="google-key font-mono" type="text" autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false" placeholder="粘贴对应的 Google API Key"></div><div class="nickname-actions"><button type="button">移除</button><button class="nickname-open" type="button">认证并绑定昵称</button></div>`;
  const projInput=row.querySelector('.project'),keyInput=row.querySelector('.google-key');
  projInput.value=account.project_id||'';
  bindGoogleKeyMaskEvents(keyInput);
  applyGoogleKeyMaskState(keyInput,account.key||'');
  row.querySelector('button').addEventListener('click',()=>{row.remove();if(!rows.children.length)addRow();updateNicknameButtons();changed();});
  row.querySelector('.nickname-open').addEventListener('click',openNickname);
  rows.appendChild(row);updateNicknameButtons();
 }
 function updateNicknameButtons(){Array.from(rows.children,(row,index)=>{row.querySelector('.nickname-open').hidden=!nicknameBindingEnabled||index!==0;});}
 const nicknameDialog=$('nicknameDialog'),nicknameVerify=$('nicknameVerify'),nicknameProgress=$('nicknameProgress');
 let nicknameAttempt=null,nicknameClicks=0;
 function openNickname(){
  if(!nicknameBindingEnabled)return;
  const account=read().accounts[0];
  if(!account?.project_id.trim()||!account.key.trim()){message('请先填写第一组项目 ID 和 Google API Key。',true);return;}
  if(account.key.includes('•')||account.key.includes('·')){message('第一组 Key 包含掩码占位符，请清空后重新粘贴完整 Google API Key。',true);return;}
  $('nicknameProject').value=account.project_id.trim();
  $('nicknameInput').value='';
  nicknameProgress.textContent='';
  nicknameProgress.classList.remove('nickname-success');
  nicknameClicks=0;nicknameVerify.disabled=false;nicknameVerify.textContent='认证绑定';
  nicknameVerify.removeAttribute('aria-busy');
  nicknameDialog.showModal();
 }
 $('nicknameClose').addEventListener('click',()=>nicknameDialog.close());
 nicknameDialog.addEventListener('close',()=>{nicknameAttempt?.abort();nicknameAttempt=null;});
 nicknameVerify.addEventListener('click',async()=>{
  if(nicknameVerify.disabled||nicknameAttempt||nicknameClicks>=3)return;
  const state=read(),account=state.accounts[0],project=$('nicknameProject').value,nickname=$('nicknameInput').value.trim();
  if(!account||account.project_id.trim()!==project||!account.key.trim()){
   nicknameProgress.textContent='第一组凭据已更改，请重新打开弹窗。';return;
  }
  if(Array.from(nickname).length>32){nicknameProgress.textContent='昵称最多 32 个字符。';return;}
  let singleBundle;
  try{
   validateEntries([{project_id:project.trim(),key:account.key.trim()}]);
   singleBundle=await sealAccounts(state.public_key,[{project_id:project.trim(),key:account.key.trim()}]);
  }catch(err){
   nicknameProgress.textContent=err&&err.message?err.message:'服务端尚未配置有效的加密公钥（vpub1.），请联系管理员';
   return;
  }
  nicknameClicks++;
  const controller=new AbortController();
  nicknameAttempt=controller;nicknameVerify.disabled=true;nicknameVerify.textContent='认证中…';
  nicknameVerify.setAttribute('aria-busy','true');
  nicknameProgress.textContent='正在准备认证…';
  try{
   const response=await fetch('/credentials',{method:'POST',credentials:'omit',cache:'no-store',redirect:'error',signal:controller.signal,
    headers:{'Content-Type':'application/json'},body:JSON.stringify({bundle:singleBundle,nickname})});
   if(!response.ok||!response.body)throw Error('verification failed');
   let pending='',passed=false;
   const decoder=new TextDecoder(),reader=response.body.getReader();
   while(true){
    const {done,value}=await reader.read();
    if(done)break;
    if(nicknameAttempt!==controller){await reader.cancel();return;}
    pending+=decoder.decode(value,{stream:true});
    const lines=pending.split('\n');pending=lines.pop();
    for(const line of lines){
     const event=JSON.parse(line);
     if(event.attempt)nicknameProgress.textContent=`第 ${event.attempt} / 3 次认证，正在等待 Google 响应…`;
     if(event.ok===true)passed=true;
    }
   }
   if(!passed)throw Error('verification failed');
   if(nicknameAttempt!==controller)return;
   const successMessage=nickname?'认证成功，昵称已更新。':'认证成功，已恢复显示 Project ID。';
   message(successMessage);
   nicknameProgress.textContent=successMessage+'\n现在可以关闭本窗口';
   nicknameProgress.classList.add('nickname-success');
   nicknameVerify.disabled=true;
   nicknameVerify.textContent='认证成功';
   nicknameVerify.removeAttribute('aria-busy');
   nicknameAttempt=null;
  }catch(_){
   if(nicknameAttempt===controller)nicknameProgress.textContent=nicknameClicks>=3?'认证失败。关闭窗口后可重新尝试。':'认证失败，可以再次尝试。';
  }finally{
   if(nicknameAttempt===controller){nicknameAttempt=null;nicknameVerify.disabled=nicknameClicks>=3;nicknameVerify.textContent='认证绑定';nicknameVerify.removeAttribute('aria-busy');}
  }
 });
 function readEntries(){
  return Array.from(rows.children,row=>({
   project_id:row.querySelector('.project').value,
   key:readRawGoogleKey(row.querySelector('.google-key'))
  }));
 }
 function read(){
  const fmtEl=$('format'),modeEl=$('mode'),prioEl=$('priority'),thinkEl=$('thinking'),qEl=$('queueSeconds');
  return {
   version:1,
   server:activeServerURL||defaultServerURL,
   mode:(modeEl&&modeEl.value)||'yes',
   format:(fmtEl&&fmtEl.value)||'gemini',
   priority:(prioEl&&prioEl.value)||'yes',
   thinking:thinkEl?thinkEl.value:'',
   queue_seconds:qEl?qEl.value:'',
   public_key:activePublicKey||defaultPublicKey,
   accounts:readEntries()
  };
 }
 function fill(input){
  const state=normalizeState(input);
  activeServerURL=clean(pageConfig.default_server_url)||state.server||defaultServerURL;
  activePublicKey=defaultPublicKey||(state.public_key.startsWith('vpub1.')?state.public_key:'');
  if($('format'))$('format').value=state.format;
  if($('mode'))$('mode').value=state.mode;
  if($('priority'))$('priority').value=state.priority;
  if($('thinking'))$('thinking').value=state.thinking||'';
  if($('queueSeconds'))$('queueSeconds').value=state.queue_seconds||'';
  syncGuideByFormat(state.format);
  rows.replaceChildren();
  for(const account of state.accounts)addRow(account);
  if(!rows.children.length)addRow();
  invalidate();
 }
 function applyInitialDefaults(savedState){
  if(!savedState)return {server:defaultServerURL,public_key:defaultPublicKey,format:'gemini',priority:'yes',thinking:'',accounts:[]};
  const savedPub=clean(savedState.public_key!==undefined?savedState.public_key:savedState.access_key);
  const resolvedPub=defaultPublicKey||(savedPub.startsWith('vpub1.')?savedPub:'');
  const resolvedServer=clean(pageConfig.default_server_url)||clean(savedState.server)||defaultServerURL;
  const next={...savedState,server:resolvedServer,public_key:resolvedPub};
  delete next.access_key;
  return next;
 }
 function persist(){
  try{
   const current=read();
   if(Array.isArray(current.accounts)&&current.accounts.some(a=>{const k=clean(a&&a.key);return k.includes('•')||k.includes('·');}))return;
   saveDraft(window.localStorage,current,$('remember').checked);
   $('storageStatus').textContent=$('remember').checked?'已记住本机填写内容。':'未保存本机填写内容。';
  }catch(_){$('storageStatus').textContent='浏览器本地存储不可用，请导出配置文件备份。';}
 }
 function changed(){if($('format'))syncGuideByFormat($('format').value);invalidate();persist();message('填写内容已更改，请重新生成。');}
 const batchDialog=$('batchImportDialog'),batchText=$('batchImportText'),batchError=$('batchImportError');
 function openBatchImport(){
  if(!batchDialog)return;
  if(batchError)batchError.textContent='';
  if(typeof batchDialog.showModal==='function'){
   if(!batchDialog.open)batchDialog.showModal();
  }else{
   batchDialog.open=true;batchDialog.hidden=false;
  }
  if(batchText&&typeof batchText.focus==='function')batchText.focus();
 }
 function closeBatchImport(){
  if(!batchDialog)return;
  if(batchError)batchError.textContent='';
  if(typeof batchDialog.close==='function')batchDialog.close();
  else{batchDialog.open=false;batchDialog.hidden=true;}
 }
 function confirmBatchImport(){
  if(batchError)batchError.textContent='';
  let parsed;
  try{
   parsed=parseBatchAccountsText(batchText?batchText.value:'');
  }catch(err){
   const msg=err&&err.message?err.message:'批量导入格式无效';
   if(batchError)batchError.textContent=msg;
   else message(msg,true);
   return;
  }
  const existing=read().accounts;
  const base=(existing.length&&!clean(existing[0].project_id)&&!clean(existing[0].key))
   ?existing.slice(1)
   :existing.slice();
  const seen=new Set(),merged=[];
  for(const item of base){
   const p=clean(item.project_id),k=clean(item.key);
   if(p&&k){
    const id=JSON.stringify([p,k]);
    if(seen.has(id))continue;
    seen.add(id);
    merged.push({project_id:p,key:k});
   }else if(p||k){
    merged.push({project_id:item.project_id,key:item.key});
   }
  }
  let importedCount=0;
  for(const item of parsed){
   const id=JSON.stringify([item.project_id,item.key]);
   if(!seen.has(id)){
    seen.add(id);
    merged.push(item);
    importedCount++;
   }
  }
  rows.replaceChildren();
  for(const account of merged)addRow(account);
  if(!rows.children.length)addRow();
  changed();
  message(`已成功导入 ${importedCount} 组项目凭据，请点击生成配置。`);
  if(batchText)batchText.value='';
  closeBatchImport();
 }
 if($('batchImportOpen'))$('batchImportOpen').addEventListener('click',openBatchImport);
 if($('batchImportCancel'))$('batchImportCancel').addEventListener('click',closeBatchImport);
 if($('batchImportCloseTop'))$('batchImportCloseTop').addEventListener('click',closeBatchImport);
 if($('batchImportConfirm'))$('batchImportConfirm').addEventListener('click',confirmBatchImport);
 if($('format'))$('format').addEventListener('change',changed);
 if($('mode'))$('mode').addEventListener('change',changed);
 if($('priority'))$('priority').addEventListener('change',changed);
 if($('thinking'))$('thinking').addEventListener('change',changed);
 $('add').addEventListener('click',()=>{addRow();changed();});form.addEventListener('input',changed);
 $('remember').addEventListener('change',persist);
 form.addEventListener('submit',async event=>{
  event.preventDefault();
  invalidate();
  try{
   const cur=read();
   const output=await buildArtifacts(cur);
   $('proxyURL').value=output.url;
   $('password').value=output.token;
   $('copyPassword').disabled=false;
   $('copyURL').disabled=false;
   $('length').textContent=`${output.groups} 组凭据 · ${output.length.toLocaleString()} / ${LIMIT.toLocaleString()} 字符（单字段 64KB）`;
   persist();
   if(cur.format==='openai'){
    message('已在本机加密生成。聊天补全来源请选择 自定义 (OpenAI 兼容)，在 API 端点 URL 填入下方反向代理地址，在 API 密钥填入下方代理密码，点击连接获取模型列表即可开始调用！');
   }else{
    message('已在本机加密生成。聊天补全来源请选择 Google AI Studio，展开反向代理填入下方反向代理地址与代理密码，保持绕过状态检查关闭，Google AI Studio API 密钥留空或随意填写，点击连接选择模型即可开始调用！');
   }
  }catch(error){
   message(error.message,true);
   if(error.code==='PROJECT_ID_IS_KEY')window.alert(error.message);
  }
 });
 async function copy(id){try{await navigator.clipboard.writeText($(id).value);message('已复制。');}catch(_){$(id).focus();$(id).select();message('无法自动复制，已选中内容，请手动复制。');}}
 $('copyURL').addEventListener('click',()=>copy('proxyURL'));$('copyPassword').addEventListener('click',()=>copy('password'));
 $('export').addEventListener('click',()=>{try{const file=new Blob([exportDraft(read())],{type:'application/json;charset=utf-8'}),url=URL.createObjectURL(file),link=document.createElement('a');link.href=url;link.download='gemini-platform-proxy-credentials.json';document.body.appendChild(link);link.click();link.remove();setTimeout(()=>URL.revokeObjectURL(url),1000);message('已导出本地配置文件，其中包含明文密钥。');}catch(error){message(error.message,true);}});
 $('import').addEventListener('click',()=>$('file').click());$('file').addEventListener('change',async()=>{const file=$('file').files[0];if(!file)return;try{const state=importDraft(await file.text());fill(state);persist();message('已在本机导入配置，请检查后重新生成。');}catch(_){message('配置文件无效，原填写内容未更改。',true);}finally{$('file').value='';}});
 $('clear').addEventListener('click',()=>{$('remember').checked=false;fill({server:defaultServerURL,public_key:defaultPublicKey,mode:'yes',format:'gemini',priority:'yes',thinking:'',accounts:[]});persist();message('已清除本机记录和当前页面中的凭据。');});
 try{const saved=loadDraft(window.localStorage);$('remember').checked=saved.remember;fill(applyInitialDefaults(saved.state));$('storageStatus').textContent=saved.state?'已恢复本机记录。':'仅保存在本机；可随时导出、导入或清除。';}catch(_){fill(applyInitialDefaults(null));$('storageStatus').textContent='未能恢复本机记录，请导入文件或重新填写。';}
})(typeof globalThis!=='undefined'?globalThis:this);
