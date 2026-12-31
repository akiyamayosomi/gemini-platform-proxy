let currentAppearanceSettings={};
(function(){
 'use strict';
 const $=id=>document.getElementById(id),esc=value=>String(value??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
 const number=value=>value==null?'-':Number.isFinite(Number(value))?Number(value).toLocaleString():'-',truncateSeconds=value=>(Math.trunc(Math.max(0,Number(value))/10)/100).toFixed(2)+'s',seconds=value=>value>0?truncateSeconds(value):'-';
 const money=(value,symbol)=>value==null?'-':symbol+Number(value).toFixed(2),cost=value=>money(value?.usd,'$')+' / '+money(value?.cny,'¥');
 const channel=value=>({express:'Express'}[value]||'-');
 let timer=null,controller=null,generation=0,paused=false,lastFull=0,pauseWhenUnfocused=false;
 const keys=new Map();
 let stickyHeaders=null;
 let tableLayout={},layoutKey='';
 let currentLbTab=0,currentLbPage=0,runScope='today';
 let historyPage=1,historyLimit=20,historyTotal=0;
 let bootId='',summaryRev=0,activeRev=0,lastUpdatedAt=0,lastFullData=null;
 let activeRowsByKey=new Map(),activeOrder=[],activeColumns=[];
 const etagByUrl=new Map();
 let winnerRows=[],winnerClock=0,winnerReceived=0;const seenWinners=new Map();
 let lastRenderData=null,lastHourlyBuckets=[],lastHourlyTzName='Asia/Shanghai',lastHourlyTzLabel='UTC+8',activeHourlyIdx=-1,activeHourlyTs=null,hourlyScrubbing=false,successRateIncludeCanceled=true,hasResolvedIncludeCanceled=false,personalRange='today',personalQueries=[],personalHistoryPage=1,personalHistoryLimit=10,personalHistoryTotal=0,personalController=null,lastPersonalFetch=0,personalRefreshNextAt=0,personalRefreshTimer=null,currentDetailCopyText='';const personalDisplayNames=new Set(),personalRefreshCooldownMs=5000,detailTableState={active:{columns:[],rows:[],live:true},history:{columns:[],rows:[],live:false},personalHistory:{columns:[],rows:[],live:false}};
 let personalStatsEnabled=true;
 const cleanGateStr=v=>typeof v==='string'?v.trim():'';
 const DEFAULT_STATUS_TZ='Asia/Shanghai';
 let statusTimezone=DEFAULT_STATUS_TZ,statusTimezoneLabel='UTC+8';
 const statusTzPartsCache=new Map(),statusTzOffsetCache=new Map();
 function isValidStatusTz(name){
  const s=cleanGateStr(name);
  if(!s||s.toLowerCase()==='local')return false;
  try{
   const dtf=new Intl.DateTimeFormat('en-US',{timeZone:s});
   return Boolean(dtf&&dtf.resolvedOptions&&dtf.resolvedOptions().timeZone);
  }catch(_){return false;}
 }
 function getStatusTzPartsDtf(tz){
  let dtf=statusTzPartsCache.get(tz);
  if(!dtf){
   dtf=new Intl.DateTimeFormat('en-CA',{timeZone:tz,year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hourCycle:'h23'});
   statusTzPartsCache.set(tz,dtf);
  }
  return dtf;
 }
 function formatStatusOffsetMinutes(min){
  if(!Number.isFinite(min)||min===0)return 'UTC';
  const sign=min>0?'+':'-',abs=Math.abs(Math.round(min)),h=Math.floor(abs/60),m=abs%60;
  return m>0?`UTC${sign}${h}:${String(m).padStart(2,'0')}`:`UTC${sign}${h}`;
 }
 function computeStatusTzLabel(tz,dateOrMs){
  const safeTz=isValidStatusTz(tz)?cleanGateStr(tz):DEFAULT_STATUS_TZ;
  const target=dateOrMs instanceof Date?dateOrMs:(dateOrMs!=null?new Date(dateOrMs):new Date());
  const d=Number.isNaN(target.getTime())?new Date():target;
  try{
   let dtf=statusTzOffsetCache.get(safeTz);
   if(!dtf){
    dtf=new Intl.DateTimeFormat('en-US',{timeZone:safeTz,timeZoneName:'shortOffset'});
    statusTzOffsetCache.set(safeTz,dtf);
   }
   const p=dtf.formatToParts(d).find(x=>x.type==='timeZoneName');
   const raw=cleanGateStr(p?.value);
   if(raw){
    if(/^(?:GMT|UTC)(?:[+-]0)?$/i.test(raw))return 'UTC';
    const m=raw.match(/^(?:GMT|UTC)([+-])(\d{1,2})(?::?(\d{2}))?$/i);
    if(m){
     const h=parseInt(m[2],10),min=m[3]?parseInt(m[3],10):0;
     if(h===0&&min===0)return 'UTC';
     return min>0?`UTC${m[1]}${h}:${String(min).padStart(2,'0')}`:`UTC${m[1]}${h}`;
    }
   }
  }catch(_){}
  try{
   const parts=statusDateParts(d.getTime(),safeTz);
   if(parts){
    const wallUtc=Date.UTC(Number(parts.year),Number(parts.month)-1,Number(parts.day),Number(parts.hour),Number(parts.minute),Number(parts.second));
    return formatStatusOffsetMinutes(Math.round((wallUtc-Math.floor(d.getTime()/1000)*1000)/60000));
   }
  }catch(_){}
  return safeTz===DEFAULT_STATUS_TZ?'UTC+8':'UTC';
 }
 function statusDateParts(ms,tzOverride){
  const n=Number(ms);
  if(!Number.isFinite(n))return null;
  const d=new Date(n);
  if(Number.isNaN(d.getTime()))return null;
  const tz=isValidStatusTz(tzOverride)?cleanGateStr(tzOverride):statusTimezone;
  try{
   const out={year:'',month:'',day:'',hour:'',minute:'',second:''};
   for(const p of getStatusTzPartsDtf(tz).formatToParts(d)){if(p.type in out)out[p.type]=p.value;}
   if(out.hour==='24')out.hour='00';
   return out;
  }catch(_){
   const pad=v=>String(v).padStart(2,'0');
   return {year:String(d.getUTCFullYear()).padStart(4,'0'),month:pad(d.getUTCMonth()+1),day:pad(d.getUTCDate()),hour:pad(d.getUTCHours()),minute:pad(d.getUTCMinutes()),second:pad(d.getUTCSeconds())};
  }
 }
 function formatStatusDate(ms,tzOverride){
  const p=statusDateParts(ms,tzOverride);
  return p?`${p.year}-${p.month}-${p.day}`:'-';
 }
 function formatStatusTime(ms,tzOverride){
  const p=statusDateParts(ms,tzOverride);
  return p?`${p.hour}:${p.minute}:${p.second}`:'-';
 }
 function formatStatusDateTime(ms,tzOverride){
  const p=statusDateParts(ms,tzOverride);
  return p?`${p.year}-${p.month}-${p.day} ${p.hour}:${p.minute}:${p.second}`:'-';
 }
 function syncStatusTimezoneDomLabels(){
  for(const id of ['leaderboardTzLabel','runTodayTzLabel','runYesterdayTzLabel']){
   const el=$(id);
   if(el)el.textContent=statusTimezoneLabel;
  }
 }
 function syncStatusTimezone(tzName,tzLabel){
  let changed=false;
  const rawName=cleanGateStr(tzName),rawLabel=cleanGateStr(tzLabel);
  if(rawName){
   if(isValidStatusTz(rawName)){
    if(statusTimezone!==rawName){statusTimezone=rawName;changed=true;}
    const nextLabel=rawLabel||computeStatusTzLabel(rawName);
    if(nextLabel&&statusTimezoneLabel!==nextLabel){statusTimezoneLabel=nextLabel;changed=true;}
   }else if(/^(?:UTC|GMT)(?:[+-]\d{1,2}(?::\d{2})?)?$/i.test(rawName)){
    const norm=rawName.replace(/^GMT/i,'UTC');
    if(statusTimezoneLabel!==norm){statusTimezoneLabel=norm;changed=true;}
   }
  }else if(rawLabel&&statusTimezoneLabel!==rawLabel){
   statusTimezoneLabel=rawLabel;changed=true;
  }
  syncStatusTimezoneDomLabels();
  return changed;
 }
 function safeStatusLoginURL(raw){
  const s=cleanGateStr(raw);
  if(s.startsWith('/')&&!s.startsWith('//')&&!/[\r\n]/.test(s))return s;
  return '/auth/discord/login?return_to=%2Fstatus';
 }
 function safeStatusAvatarURL(raw){
  const s=cleanGateStr(raw);
  if(/^https:\/\/[^\s"'<>]+$/i.test(s))return s;
  return '';
 }
 function pickStatusDiscordName(user){
  if(!user||typeof user!=='object')return '';
  return cleanGateStr(user.display_name)||cleanGateStr(user.guild_nick)||cleanGateStr(user.global_name)||cleanGateStr(user.username)||cleanGateStr(user.id);
 }
 function readPublicStatusGate(){
  const fallback={enabled:false,required:false,authenticated:false,verified:false,show_header_when_unauthenticated:true,reason:'',reason_code:'',custom_notice:'',credential_notice:'',timezone:'',timezone_label:'',login_url:'/auth/discord/login?return_to=%2Fstatus',user:null};
  try{
   const el=$('publicStatusGate');
   const raw=typeof el?.textContent==='string'?el.textContent.trim():'';
   if(!raw||raw==='{{PUBLIC_STATUS_GATE}}')return fallback;
   const parsed=JSON.parse(raw);
   if(!parsed||typeof parsed!=='object')return fallback;
   return {
    enabled:parsed.enabled===true,
    required:parsed.required===true,
    authenticated:parsed.authenticated===true,
    verified:parsed.verified===true,
    show_header_when_unauthenticated:parsed.show_header_when_unauthenticated!==false,
    reason:cleanGateStr(parsed.reason),
    reason_code:cleanGateStr(parsed.reason_code),
    custom_notice:cleanGateStr(parsed.custom_notice),
    credential_notice:cleanGateStr(parsed.credential_notice),
    timezone:cleanGateStr(parsed.timezone),
    timezone_label:cleanGateStr(parsed.timezone_label),
    login_url:safeStatusLoginURL(parsed.login_url),
    user:(parsed.user&&typeof parsed.user==='object')?{...parsed.user}:null
   };
  }catch(_){return fallback;}
 }
 function resolveStatusGateReason(gate){
  const code=cleanGateStr(gate?.reason_code).toLowerCase();
  const rawReason=cleanGateStr(gate?.reason);
  if(!code||code==='not_logged_in'||code==='unauthenticated'){
   return {badge:'尚未登录',detail:'',tone:'info',showReason:false,isNotConfigured:false};
  }
  if(code==='identity_not_met'||code==='not_in_guild'||code==='missing_role'){
   return {badge:'不符合身份要求',detail:'不符合身份要求',tone:'warning',showReason:true,isNotConfigured:false};
  }
  const catalog={
   not_configured:{badge:'服务未完成配置',detail:'管理员已启用 Discord 社区身份验证，但尚未完成 OAuth2 应用配置，暂时无法登录验证，请联系站点管理员。',tone:'warning',isNotConfigured:true},
   banned:{badge:'账号已被限制访问',detail:'当前 Discord 账号已被管理员限制访问本服务，如有疑问请联系站点管理员。',tone:'error',isNotConfigured:false},
   revoked:{badge:'需要重新验证',detail:'当前代理密码已失效或被要求重验，请重新使用 Discord 登录验证。',tone:'error',isNotConfigured:false},
   expired:{badge:'代理密码已过期',detail:'代理密码有效期已过，请点击下方按钮重新验证以续期，续期后原有代理密码将继续生效。',tone:'warning',isNotConfigured:false},
   epoch_changed:{badge:'需要重新验证',detail:'管理员已执行全员代理密码失效，请重新使用 Discord 登录验证。',tone:'warning',isNotConfigured:false},
   revoked_all:{badge:'全员代理密码已失效',detail:'管理员已执行全员代理密码失效，请重新使用 Discord 登录验证。',tone:'warning',isNotConfigured:false},
   session_expired:{badge:'会话已失效',detail:'当前 Discord 验证会话已失效，请重新登录验证以继续查看实时状态大厅。',tone:'warning',isNotConfigured:false},
   oauth_failed:{badge:'登录验证失败',detail:'Discord 登录验证未完成或已取消，请重新点击下方按钮尝试验证。',tone:'error',isNotConfigured:false},
   oauth_denied:{badge:'已取消授权',detail:'你取消了 Discord 授权登录，如需查看实时状态大厅请重新完成验证。',tone:'warning',isNotConfigured:false},
   invalid_state:{badge:'验证状态已过期',detail:'本次登录校验状态已过期，请重新点击下方按钮发起 Discord 验证。',tone:'warning',isNotConfigured:false},
   state_invalid:{badge:'验证状态已过期',detail:'本次登录校验状态已过期，请重新点击下方按钮发起 Discord 验证。',tone:'warning',isNotConfigured:false}
  };
  const matched=catalog[code]||{badge:'验证未通过',detail:'Discord 社区身份验证未通过，请重新登录验证。',tone:'warning',isNotConfigured:false};
  return {badge:matched.badge,detail:rawReason||matched.detail,tone:matched.tone,showReason:true,isNotConfigured:matched.isNotConfigured};
 }
 let statusGate=readPublicStatusGate();
 if(statusGate.timezone||statusGate.timezone_label)syncStatusTimezone(statusGate.timezone,statusGate.timezone_label);
 else syncStatusTimezoneDomLabels();
 let statusGateLocked=Boolean(statusGate.required&&!statusGate.verified);
 const statusFetchCredentials=()=>(statusGate.enabled||statusGate.required)?'same-origin':'omit';
 const setAttr=(el,name,val)=>{if(el&&typeof el.setAttribute==='function')el.setAttribute(name,val);};
 const isMeName=name=>Boolean(name&&personalDisplayNames.size&&personalDisplayNames.has(String(name)));
 const focused=()=>!pauseWhenUnfocused||(!document.hidden&&(typeof document.hasFocus!=='function'||document.hasFocus()));
 const viewerStorageKey='gpp_status_viewer';
 let viewerId='',nextViewerHeartbeat=0;
 function viewerHeartbeat(){
  if(document.hidden||Date.now()<nextViewerHeartbeat)return;
  try{
   const saved=window.localStorage.getItem(viewerStorageKey);
   if(/^[a-f0-9]{32}$/.test(saved))viewerId=saved;
  }catch(_){}
  if(!viewerId&&window.crypto){
   viewerId=Array.from(window.crypto.getRandomValues(new Uint8Array(16)),byte=>byte.toString(16).padStart(2,'0')).join('');
   try{window.localStorage.setItem(viewerStorageKey,viewerId);}catch(_){}
  }
  if(viewerId)return {'X-Arena-Viewer':viewerId};
 }
 const draftStorageKey='gpp-credential-builder',draftPrefKey=draftStorageKey+'.remember',personalStorageKey='gpp_status_personal',statusNoticeHideKey='gpp_status_notice_hide';
 function readStatusNoticeHidden(){
  try{return window.localStorage?.getItem(statusNoticeHideKey)==='1';}catch(_){return false;}
 }
 function saveStatusNoticeHidden(flag){
  try{
   const storage=window.localStorage;
   if(!storage)return;
   if(flag)storage.setItem(statusNoticeHideKey,'1');
   else storage.removeItem(statusNoticeHideKey);
  }catch(_){}
 }
 function cleanIdentityList(list,max=10){
  const out=[],seen=new Set();
  for(const raw of list||[]){
   const item=String(raw??'').trim();
   if(!item||seen.has(item))continue;
   seen.add(item);out.push(item);
   if(max>0&&out.length>=max)break;
  }
  return out;
 }
 function readCredentialDraftProjects(){
  try{
   const storage=window.localStorage;
   if(!storage||storage.getItem(draftPrefKey)==='false')return [];
   const raw=storage.getItem(draftStorageKey);
   if(!raw)return [];
   const parsed=JSON.parse(raw);
   if(!parsed||!Array.isArray(parsed.accounts))return [];
   return cleanIdentityList(parsed.accounts.map(a=>a?.project_id));
  }catch(_){return [];}
 }
 function readPersonalQueries(){
  try{
   const storage=window.localStorage;
   if(!storage)return [];
   const raw=storage.getItem(personalStorageKey);
   if(!raw)return [];
   const parsed=JSON.parse(raw);
   return Array.isArray(parsed)?cleanIdentityList(parsed):[];
  }catch(_){return [];}
 }
 function savePersonalQueries(list){
  try{
   const storage=window.localStorage;
   if(!storage)return;
   const cleaned=cleanIdentityList(list);
   if(cleaned.length)storage.setItem(personalStorageKey,JSON.stringify(cleaned));
   else storage.removeItem(personalStorageKey);
  }catch(_){}
 }

 function html(id,key,value){const el=$(id);if(!el||keys.get(id)===key)return;keys.set(id,key);el.innerHTML=typeof value==='function'?value():value;if(['active','history','personalHistory','personalModels'].includes(id))stickyHeaders?.refresh();}

 // The horizontal overflow wrappers trap CSS sticky positioning. Float only a
 // presentation copy of the current header; the accessible table stays intact.
 function createViewportTableHeaders(){
  if(typeof document.createElement!=='function'||typeof window.requestAnimationFrame!=='function')return null;
  const ids=['active','history','personalHistory','personalModels'];
  const overlay=document.createElement('div');
  overlay.className='table arena-floating-header';overlay.hidden=true;
  overlay.setAttribute('aria-hidden','true');document.body.appendChild(overlay);
  let frame=0,current=null,dirty=true,sources=[];
  const observer=typeof ResizeObserver==='function'?new ResizeObserver(()=>{dirty=true;schedule();}):null;
  function schedule(){if(!frame)frame=window.requestAnimationFrame(update);}
  function refresh(){
   observer?.disconnect();sources=[];
   for(const id of ids){
    const wrapper=$(id),table=wrapper?.querySelector('table'),head=table?.tHead;
    if(!head)continue;
    sources.push({wrapper,table,head});observer?.observe(wrapper);observer?.observe(table);
    for(const cell of head.rows[0]?.cells||[])observer?.observe(cell);
   }
   dirty=true;schedule();
  }
  function update(){
   frame=0;
   if(document.hidden){overlay.hidden=true;return;}
   let selected=null,rect,headRect,tableRect;
   for(const source of sources){
    const h=source.head.getBoundingClientRect(),t=source.table.getBoundingClientRect();
    if(h.height>0&&h.top<0&&t.bottom>0){selected=source;headRect=h;tableRect=t;break;}
   }
   if(!selected){overlay.hidden=true;return;}
   rect=selected.wrapper.getBoundingClientRect();
   const left=Math.max(0,rect.left+selected.wrapper.clientLeft);
   const right=Math.min(document.documentElement.clientWidth,rect.left+selected.wrapper.clientLeft+selected.wrapper.clientWidth);
   if(right<=left){overlay.hidden=true;return;}
   if(current!==selected||dirty){
    current=selected;dirty=false;
    const clone=document.createElement('table'),cols=document.createElement('colgroup');
    for(const cell of selected.head.rows[0].cells){
     const col=document.createElement('col');col.style.width=cell.getBoundingClientRect().width+'px';cols.appendChild(col);
    }
    const head=selected.head.cloneNode(true);
    clone.className=selected.table.className;
    // The floating copy no longer has the original .card ancestors. Snapshot
    // responsive typography and padding instead of falling back to desktop CSS.
    const properties=['font-family','font-size','font-weight','font-style','font-variant','line-height','letter-spacing','word-spacing','text-align','text-transform','white-space','vertical-align','padding-top','padding-right','padding-bottom','padding-left','box-sizing'];
    const copies=head.querySelectorAll('th');
    Array.from(selected.head.querySelectorAll('th')).forEach((cell,index)=>{
     const copy=copies[index],style=window.getComputedStyle(cell);
     for(const name of properties)copy.style.setProperty(name,style.getPropertyValue(name));
     const label=cell.querySelector('.cell-label'),copyLabel=copy.querySelector('.cell-label');
     if(label&&copyLabel){const width=label.getBoundingClientRect().width+'px';copyLabel.style.width=width;copyLabel.style.maxWidth=width;}
    });
    clone.appendChild(cols);clone.appendChild(head);
    clone.style.width=tableRect.width+'px';clone.style.minWidth='0';clone.style.tableLayout='fixed';
    overlay.className='table arena-floating-header'+(selected.wrapper.classList.contains('personal-model-table')?' personal-model-table':'');
    overlay.replaceChildren(clone);
   }
   const clone=overlay.firstElementChild;
   clone.style.transform=`translateX(${tableRect.left-left}px)`;
   overlay.style.left=left+'px';overlay.style.width=(right-left)+'px';
   overlay.style.height=headRect.height+'px';
   overlay.style.top=Math.min(0,tableRect.bottom-headRect.height)+'px';
   overlay.hidden=false;
  }
  // One frame at most per scroll/resize batch, no polling or network requests.
  document.addEventListener('scroll',schedule,{capture:true,passive:true});
  window.addEventListener('resize',()=>{dirty=true;schedule();},{passive:true});
  window.addEventListener('pageshow',schedule);
  window.addEventListener('pagehide',()=>{overlay.hidden=true;});
  document.addEventListener('visibilitychange',schedule);
  refresh();return {refresh};
 }
 function metrics(id,values){const key=JSON.stringify(values);html(id,key,()=>values.map(([label,value,note])=>`<div class="metric"><span>${esc(label)}</span><strong class="${String(value).length>14?'metric-long':''}">${esc(value)}</strong>${note==null?'':`<small class="metric-note">${esc(note)}</small>`}</div>`).join(''));}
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
 const INTERCEPT_LABEL='请求非法';
 const INTERCEPT_STATUS_LABEL='请求非法 (｀д´)';
 const TIMEOUT_FINISH_LABEL='超时收尾';
 const TIMEOUT_STATUS_LABEL='超时收尾 (¬_¬)';
 const isInterceptStateText=v=>v===INTERCEPT_LABEL||v===INTERCEPT_STATUS_LABEL;
 const publicSecretDisplayPattern=/(?:(?:vxe1|vx1|vpriv1)\.[A-Za-z0-9_-]{8,}|dp1\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}|AQ\.[A-Za-z0-9_-]{16,}|AIza[A-Za-z0-9_-]{16,}|sk-[A-Za-z0-9_-]{16,}|Bearer\s+[^\s"<>]+)/gi;
 const resolveIncludeCanceled=value=>value!==false;
 function successRateLabel(includeCanceled=true){
  return includeCanceled?'成功率（含取消）':'成功率（不含取消）';
 }
 function computeSuccessRate(requests,success,canceled,includeCanceled=true){
  const req=Math.max(0,Number(requests)||0);
  const ok=Math.max(0,Number(success)||0);
  const can=Math.max(0,Number(canceled)||0);
  const denominator=includeCanceled?req:Math.max(0,req-can);
  const clampedOk=denominator>0?Math.min(ok,denominator):0;
  const pct=denominator>0?(100*clampedOk/denominator):null;
  return {
   requests:req,
   success:ok,
   canceled:can,
   denominator,
   clampedOk,
   pct,
   text:pct==null?'-':pct.toFixed(2)+'%',
   includeCanceled:Boolean(includeCanceled)
  };
 }
 function maskDisplaySecrets(value){
  return String(value??'').replace(publicSecretDisplayPattern,'[已隐藏凭据]');
 }
 function isInterceptedRow(row){
  if(!row||typeof row!=='object')return false;
  if(row.local_intercept===true||row.local_intercept===1)return true;
  if(isInterceptStateText(row.result)||isInterceptStateText(row.raw_status)||isInterceptStateText(row.state))return true;
  if(row.finish_reason&&typeof row.finish_reason==='object'&&isInterceptStateText(row.finish_reason.label))return true;
  return false;
 }
 function extractInterceptSummary(row){
  if(!row||typeof row!=='object')return '';
  const candidates=[];
  if(row.finish_reason&&typeof row.finish_reason==='object'&&typeof row.finish_reason.detail==='string'&&row.finish_reason.detail.trim()){
   candidates.push(row.finish_reason.detail.trim());
  }
  if(typeof row.error_reason==='string'&&row.error_reason.trim())candidates.push(row.error_reason.trim());
  if(typeof row.intercept_reason==='string'&&row.intercept_reason.trim())candidates.push(row.intercept_reason.trim());
  if(!candidates.length&&row.finish_reason&&typeof row.finish_reason==='object'&&typeof row.finish_reason.label==='string'){
   const lbl=row.finish_reason.label.trim();
   if(lbl&&!isInterceptStateText(lbl))candidates.push(lbl);
  }
  if(!candidates.length)return '';
  return maskDisplaySecrets(candidates[0]).trim();
 }
 function formatStateLabel(value){
  const text=String(value??'');
  if(text===INTERCEPT_LABEL)return INTERCEPT_STATUS_LABEL;
  if(text===TIMEOUT_FINISH_LABEL)return TIMEOUT_STATUS_LABEL;
  return text;
 }
 const pvpStatusColor=new Map([
  ['准备请求 (･ω･)ﾉ','pvp-gray'],
  ['PVP中 (ง •̀_•́)ง','pvp-yellow'],
  ['酝酿中 (･ω･?)','pvp-blue'],
  ['输出中 (ﾉ>ω<)ﾉ','pvp-blue'],
  ['P输了 (´;ω;`)','pvp-red'],
  ['出错了 (; ´Д｀)','pvp-red'],
  ['成功结束 (๑•̀ㅂ•́)و','pvp-green'],
  ['出字取消 Σ(ﾟДﾟ)!!','pvp-gray'],
  ['请求取消 (´-ω-`)','pvp-gray'],
  ['失败收场 (つд⊂)','pvp-red'],
  [INTERCEPT_STATUS_LABEL,'pvp-intercept'],
  [INTERCEPT_LABEL,'pvp-intercept'],
  [TIMEOUT_STATUS_LABEL,'pvp-yellow'],
  [TIMEOUT_FINISH_LABEL,'pvp-yellow'],
 ]);
 function resolveStateTone(value){
  const text=String(value??'');
  return pvpStatusColor.get(text)||'pvp-red';
 }
 function displayColumnLabel(column){
  const raw=String(column?.label??'');
  if(column?.id==='pvp_attempts'&&/pvp/i.test(raw))return '总尝试次数';
  return raw.replace(/PVP\s*次数/gi,'总尝试次数').replace(/PVP\s*时长/gi,'首包耗时').replace(/PVP\s*状态/gi,'调度状态');
 }
 const finishReasonTone=new Map([
  ['正常完成','success'],
  [INTERCEPT_LABEL,'intercept'],
  [INTERCEPT_STATUS_LABEL,'intercept'],
  [TIMEOUT_FINISH_LABEL,'warning'],
  [TIMEOUT_STATUS_LABEL,'warning'],
  ...['达到输出上限','审查截断','安全拦截','版权拦截','屏蔽词拦截','禁止内容','敏感个人信息','图片安全拦截','其它原因结束'].map(label=>[label,'warning']),
  ...['用户取消','出字取消'].map(label=>[label,'muted']),
  ...['工具调用错误','响应格式错误','意外工具调用','管理员取消','上游取消','版本更新','客户端断连','意外中断'].map(label=>[label,'error']),
 ]);
 function resolveFinishReasonTone(label){
  const text=String(label??'').trim();
  return finishReasonTone.get(text)||(/^HTTP \d{3}$/.test(text)?'error':'');
 }
 function resolveFinishReasonValue(row,column){
  const intercepted=isInterceptedRow(row);
  const raw=row?.[column.id];
  if(raw&&typeof raw==='object'){
   const rawLabel=String(raw.label??'').trim();
   let label=rawLabel===INTERCEPT_STATUS_LABEL?INTERCEPT_LABEL:(rawLabel===TIMEOUT_STATUS_LABEL?TIMEOUT_FINISH_LABEL:rawLabel);
   if(!label&&intercepted)label=INTERCEPT_LABEL;
   const rawDetail=typeof raw.detail==='string'&&raw.detail.trim()?maskDisplaySecrets(raw.detail).trim():'';
   const detail=rawDetail||(intercepted?extractInterceptSummary(row):'');
   return {label:label||'-',detail};
  }
  if(intercepted){
   return {label:INTERCEPT_LABEL,detail:extractInterceptSummary(row)};
  }
  return null;
 }
 function renderFinishReason(value){
  const label=String(value?.label??'');
  const detail=value?.detail?maskDisplaySecrets(value.detail):'';
  const tone=resolveFinishReasonTone(label);
  const cls=tone?`finish-${tone}`:'';
  return `<span${cls?` class="${cls}"`:''} title="${esc(detail)}">${esc(label)}</span>`;
 }
 const liveDurationFieldIds=new Set(['elapsed_ms','current_wait_ms','brewing_ms','retry_wait_ms']);
 const zeroAwareDurationIds=new Set(['current_wait_ms','brewing_ms','retry_wait_ms']);
 function formatOutboundModeCell(value){
  if(value==='direct')return '直连';
  if(value==='proxy')return '代理池';
  return String(value);
 }
 function formatPercentText(value){
  if(typeof value==='number'&&Number.isFinite(value))return value.toFixed(1)+'%';
  return String(value);
 }
 function formatDurationByColumn(value,columnId){
  if(value==null)return '-';
  if(zeroAwareDurationIds.has(columnId))return Number(value)>=0?truncateSeconds(value):'-';
  return seconds(value);
 }
 function cell(row,column,columns=[]){
  const intercepted=isInterceptedRow(row);
  if(column.kind==='finish'){
   const fin=resolveFinishReasonValue(row,column);
   return fin?renderFinishReason(fin):'-';
  }
  if(intercepted){
   if(column.id==='result'){
    return `<span class="pvp-state pvp-intercept">${esc(INTERCEPT_LABEL)}</span>`;
   }
   if(column.id==='raw_status'||column.id==='state'){
    return `<span class="pvp-state pvp-intercept">${esc(INTERCEPT_STATUS_LABEL)}</span>`;
   }
  }
  const value=row[column.id];
  if(value==null)return '-';
  if(['state','raw_status'].includes(column.id)){
   const display=formatStateLabel(value);
   return `<span class="pvp-state ${resolveStateTone(display)}">${esc(display)}</span>`;
  }
  if(column.id==='error_reason')return esc(maskDisplaySecrets(value));
  if(column.id==='outbound_mode')return esc(formatOutboundModeCell(value));
  if(column.id==='cache_hit_rate'||column.id==='thought_ratio')return esc(formatPercentText(value));
  switch(column.kind){
   case 'duration':return formatDurationByColumn(value,column.id);
   case 'waiting':return truncateSeconds(value);
   case 'time':{if(!(Number(value)>0))return '-';const ms=Number(value)*1000;return `<time class="cell-time"><span>${esc(formatStatusDate(ms))}</span><span>${esc(formatStatusTime(ms))}</span></time>`;}
   case 'number':return column.id==='record_id'?esc(String(value)):number(value);
   case 'boolean':return `<span class="bool-badge ${value?'is-yes':'is-no'}">${value?'是':'否'}</span>`;
   case 'channel':return channel(value);
   case 'cost':return esc(cost(value));
   case 'tps':return Number(value).toFixed(2);
   case 'decimal':return esc(Number(value).toFixed(6));
   default:return esc(value);
  }
 }
 function columnClass(column){
  if(['username','id','record_id','active_id','request_id','express_project','express_group','credential_projects','api_key_name'].includes(column.id))return 'col-id';
  if(['model','requested_model','family'].includes(column.id))return 'col-model';
  if(['node_name','node_address'].includes(column.id))return 'col-node';
  if(['error_reason','usage_metadata','cost_details','tool_transport_audit','finish_reason'].includes(column.id))return 'col-detail';
  if(['cache_hit_rate','thought_ratio','queue_timeout_sec'].includes(column.id))return 'col-number';
  if(['number','duration','waiting','decimal','tps'].includes(column.kind))return 'col-number';
  if(column.kind==='boolean')return 'col-bool';
  if(column.kind==='cost')return 'col-cost';
  if(column.kind==='time')return 'col-time';
  return 'col-text';
 }
 const isLongField=id=>['username','model','requested_model','node_name','node_address','express_project','express_group','credential_projects','error_reason','usage_metadata','cost_details','tool_transport_audit'].includes(id);
 function preferredWidth(column,live){
  const k=live?'active_widths':'history_widths';
  const width=tableLayout[k]?.[column.id];
  return Number.isSafeInteger(width)&&width>0?width:0;
 }
 function isEllipsis(column,live){
  const k=live?'active_ellipsis':'history_ellipsis';
  return tableLayout[k]?.[column.id]??['ellipsis1','ellipsis3'].includes(tableLayout.overflow_mode);
 }
 function isSmallFont(column,live){
  const k=live?'active_small_font':'history_small_font';
  return tableLayout[k]?.[column.id]??Boolean(tableLayout.shrink_long&&isLongField(column.id));
 }
 function cellValueClasses(column,live){
  const cls=['cell-value'];
  if(isSmallFont(column,live))cls.push('cell-small-font');
  if(tableLayout.overflow_mode==='scroll')cls.push('cell-scroll');
  else if(isEllipsis(column,live)){
   cls.push(tableLayout.overflow_mode==='ellipsis1'?'cell-ellipsis-1':'cell-ellipsis-3');
  }
  return cls.join(' ');
 }
 function cellText(row,column){
  if(column.kind==='finish'){
   const fin=resolveFinishReasonValue(row,column);
   if(!fin)return '-';
   return fin.detail?`${fin.label} ${fin.detail}`:fin.label;
  }
  if(isInterceptedRow(row)){
   if(column.id==='raw_status'||column.id==='state')return INTERCEPT_STATUS_LABEL;
   if(column.id==='result')return INTERCEPT_LABEL;
  }
  const value=row[column.id];
  if(value==null)return '-';
  if(column.id==='raw_status'||column.id==='state')return formatStateLabel(value);
  if(column.id==='error_reason')return maskDisplaySecrets(value);
  if(column.id==='outbound_mode')return formatOutboundModeCell(value);
  if(column.id==='cache_hit_rate'||column.id==='thought_ratio')return formatPercentText(value);
  if(column.kind==='boolean')return value?'是':'否';
  if(column.kind==='cost')return cost(value);
  if(column.kind==='waiting')return truncateSeconds(value);
  if(column.kind==='duration')return formatDurationByColumn(value,column.id);
  if(column.kind==='time')return Number(value)>0?formatStatusDateTime(Number(value)*1000):'-';
  return typeof value==='object'?JSON.stringify(value):String(value);
 }
 function fieldStyle(size){return size?` style="width:${Math.max(1,size-2*(tableLayout.cell_padding||13))}px;max-width:${Math.max(1,size-2*(tableLayout.cell_padding||13))}px"`:'';}

 function table(rows,columns,live,highlightMe=true,detailSource=''){
  if(detailSource)detailTableState[detailSource]={rows:Array.isArray(rows)?rows:[],columns:Array.isArray(columns)?columns:[],live:Boolean(live)};
  if(!columns.length)return '<p class="hint">管理员未启用显示字段</p>';if(!rows.length)return '<p class="hint">暂无记录</p>';
  return `<table class="natural-table"><thead><tr>${columns.map(column=>{const size=preferredWidth(column,live),colLabel=displayColumnLabel(column);return `<th class="${columnClass(column)} field-${esc(column.id)}" title="${esc(colLabel)}"><div class="cell-label"${fieldStyle(size)}>${esc(colLabel)}</div></th>`;}).join('')}</tr></thead><tbody>${rows.map((row,i)=>{const rowCls=[detailSource?'detail-row':'',highlightMe&&isMeName(row.username)?'is-me':'',isInterceptedRow(row)?'is-intercepted':''].filter(Boolean).join(' ');const rowAttr=detailSource?` data-detail-table="${esc(detailSource)}" data-detail-idx="${i}" tabindex="0"`:'';return `<tr${rowCls?` class="${rowCls}"`:''}${rowAttr}>${columns.map(column=>{const size=preferredWidth(column,live),cls=cellValueClasses(column,live),titleText=cellText(row,column);return `<td class="${columnClass(column)} field-${esc(column.id)}"><div class="${cls}"${fieldStyle(size)}${live&&liveDurationFieldIds.has(column.id)?` data-active-age="${i}" data-live-field="${column.id}"`:''} title="${esc(titleText)}">${cell(row,column,columns)}</div></td>`;}).join('')}</tr>`;}).join('')}</tbody></table>`;
 }

 function applyTableLayout(layout){
  const merged=layout||tableLayout||{};
  const key=JSON.stringify(merged);if(key===layoutKey)return;tableLayout=merged;layoutKey=key;
  const style=document.documentElement?.style;if(!style)return;
  const n=(k,d)=>Number.isSafeInteger(merged[k])&&merged[k]>0?merged[k]:d;
  const pad=n('cell_padding',13);
  for(const [k,value] of Object.entries({'page-width':n('page_width',1400),'cell-padding':pad,'cell-font':n('font_size',13),'small-font':n('small_font_size',11),'header-font':n('header_font_size',13)}))style.setProperty('--public-'+k,value+'px');
  const effRowH=merged.row_height===-1?0:n('row_height',69);
  style.setProperty('--public-row-height',effRowH>0?effRowH+'px':'auto');
  style.setProperty('--public-header-height',merged.header_height>0?merged.header_height+'px':'auto');
  style.setProperty('--public-cell-height',effRowH>0?Math.max(18,effRowH-16)+'px':'none');
 }

 function renderWinners(data){
  if(Array.isArray(data.winners)){winnerRows=data.winners;winnerClock=Number(data.updated_at)||Date.now();winnerReceived=Date.now();}
  const now=winnerClock+Date.now()-winnerReceived,rows=winnerRows.filter(row=>row.expires_at===0||row.expires_at>now);
  const visibleIDs=new Set(rows.map(row=>row.id));for(const id of seenWinners.keys())if(!visibleIDs.has(id))seenWinners.delete(id);
  let celebrate=false;for(const row of rows){if(!seenWinners.has(row.id)){seenWinners.set(row.id,row.expires_at);if(now-row.won_at<5000)celebrate=true;}}
  const key=JSON.stringify([rows,Array.from(personalDisplayNames)]);if(keys.get('winners')===key)return;
  const party=celebrate?`<div class="winner-confetti" aria-hidden="true">${Array.from({length:12},(_,i)=>`<i style="--x:${(i-5.5)*19}px;--y:${-45-(i%4)*17}px;--turn:${i*47}deg;--delay:${i%3*45}ms;--hue:${i*31}"></i>`).join('')}</div>`:'';
  html('winners',key,party+(rows.length?rows.map(row=>{const me=isMeName(row.username);return `<article class="winner-entry${me?' is-me':''}"><span class="winner-crown" aria-hidden="true">⚡</span><div><strong>${esc(row.username||'匿名用户')}</strong><span class="winner-model">${esc(row.model)}</span><span class="hint">首包耗时 <b>${esc(seconds(row.first_ms))}</b></span></div></article>`;}).join(''):'<p class="hint winner-empty">近期暂无最快响应记录</p>'));
 }

 function renderActive(data){
  const active=data.active||[],columns=data.active_columns||[];
  const badge=$('activeBadge')||$('activeCountBadge');
  if(badge&&data.active_count!==undefined)badge.textContent=`在途 ${number(data.active_count)} · 输出中 ${number(data.output_count??0)}`;
  const key=JSON.stringify([statusTimezone,layoutKey,columns,active.map(({elapsed_ms,current_wait_ms,brewing_ms,retry_wait_ms,...rest})=>rest),Array.from(personalDisplayNames)]);
  if(keys.get('active')===key){
   detailTableState.active={rows:active,columns,live:true};
   document.querySelectorAll('[data-active-age]').forEach(cellEl=>{const row=active[Number(cellEl.dataset.activeAge)];if(row){const field=cellEl.dataset.liveField||'elapsed_ms',formatted=formatDurationByColumn(row[field],field);cellEl.textContent=formatted;setAttr(cellEl,'title',formatted);}});
  }else html('active',key,table(active,columns,true,true,'active'));
 }

 function renderRunMetrics(id,run,includeCanceled=successRateIncludeCanceled){
  if(!run||!$(id))return;
  const rate=computeSuccessRate(run.requests,run.success,run.canceled,includeCanceled);
  const intercepted=Math.max(0,Number(run.intercepted)||0);
  const reqNote=intercepted>0?'另请求非法 '+number(intercepted)+' 条':null;
  const nonCanceledErrors=run.errors==null?null:Math.max(0,Number(run.errors)-Number(run.canceled||0));
  const failItem=includeCanceled
   ?['失败（含取消）',number(run.errors),'其中取消 '+number(run.canceled)+' 条']
   :['失败（不含取消）',number(nonCanceledErrors),'另取消 '+number(run.canceled)+' 条'];
  metrics(id,[['总请求次数',number(run.requests),reqNote],['成功',number(run.success)],failItem,[successRateLabel(includeCanceled),rate.text],['累计输入token',number(run.prompt_tokens)],['累计输出token',number(run.output_tokens)],['累计缓存token',number(run.cached_tokens)],['累计花费',cost({usd:run.cost_usd,cny:run.cost_cny})],['平均首包耗时',seconds(run.avg_first_ms)],['平均TTFT',seconds(run.avg_attempt_ms)],['平均总耗时',seconds(run.avg_total_ms)],['平均TPS',run.avg_tps==null?'-':Number(run.avg_tps).toFixed(2)]]);
 }

 function resolveHourlyTimezone(hourly){
  const hTz=cleanGateStr(hourly?.timezone);
  const hLbl=cleanGateStr(hourly?.timezone_label);
  let tzName=statusTimezone,tzLabel=statusTimezoneLabel;
  if(hTz){
   if(isValidStatusTz(hTz)){
    tzName=hTz;
    tzLabel=hLbl||computeStatusTzLabel(hTz);
   }else if(/^(?:UTC|GMT)(?:[+-]\d{1,2}(?::\d{2})?)?$/i.test(hTz)){
    tzLabel=hLbl||hTz.replace(/^GMT/i,'UTC');
   }
  }else if(hLbl){
   tzLabel=hLbl;
  }
  return {tzName,tzLabel};
 }
 function formatTZParts(unixSec,tzName=lastHourlyTzName){
  const p=statusDateParts(Number(unixSec)*1000,tzName);
  if(!p)return {month:'01',day:'01',hour:'00'};
  return {month:p.month,day:p.day,hour:p.hour};
 }
 function formatTZHour(unixSec,tzName=lastHourlyTzName){
  const p=formatTZParts(unixSec,tzName);
  return `${p.month}/${p.day} ${p.hour}:00`;
 }
 function formatTZRange(unixSec,tzName=lastHourlyTzName){
  const s=formatTZParts(unixSec,tzName),e=formatTZParts(Number(unixSec)+3600,tzName);
  return `${s.month}/${s.day} ${s.hour}:00–${e.hour}:00`;
 }
 function hourlySuccessTone(success,denominator){
  const denom=Number(denominator)||0,ok=Math.max(0,Number(success)||0);
  if(denom<=0)return 'empty';
  const clampedOk=Math.min(ok,denom);
  if(clampedOk*100>=denom*75)return 'high';
  if(clampedOk*100>=denom*60)return 'mid';
  return 'low';
 }
 function evaluateHourlyBucket(bucket,includeCanceled=successRateIncludeCanceled){
  const rate=computeSuccessRate(bucket?.requests,bucket?.success,bucket?.canceled,includeCanceled);
  const tone=hourlySuccessTone(rate.success,rate.denominator);
  return {...rate,tone};
 }
 function formatHourlyReadout(bucket,includeCanceled=successRateIncludeCanceled,tzName=lastHourlyTzName){
  if(!bucket)return '';
  const evald=evaluateHourlyBucket(bucket,includeCanceled);
  const range=formatTZRange(bucket.hour||0,tzName);
  const scopeText=includeCanceled?'含取消':'不含取消';
  if(evald.requests<=0){
   return `${esc(range)} · <b class="hourly-val tone-empty">无请求</b>`;
  }
  if(evald.denominator<=0){
   return `${esc(range)} · <b class="hourly-val tone-empty">无有效请求</b><span class="hourly-meta">（${esc(scopeText)} · 取消 ${esc(number(evald.canceled))} 条）</span>`;
  }
  return `${esc(range)} · <b class="hourly-val tone-${evald.tone}">${esc(evald.text)}</b><span class="hourly-meta">（${esc(scopeText)} · 取消 ${esc(number(evald.canceled))} 条）</span>`;
 }
 function positionHourlyReadout(idx=activeHourlyIdx){
  const readout=$('loadHourlyReadout'),el=$('loadHourly');
  if(!readout||!el)return;
  if(!(idx>=0&&idx<lastHourlyBuckets.length)){
   readout.hidden=true;
   readout.classList?.remove('is-measured');
   return;
  }
  readout.hidden=false;
  const pct=((idx+0.5)/lastHourlyBuckets.length)*100;
  const plot=typeof el.querySelector==='function'?el.querySelector('.load-hourly-plot'):null;
  const slots=typeof el.querySelectorAll==='function'?el.querySelectorAll('.load-hourly-slot'):[];
  const slot=slots[idx];
  const plotRect=typeof plot?.getBoundingClientRect==='function'?plot.getBoundingClientRect():null;
  const slotRect=typeof slot?.getBoundingClientRect==='function'?slot.getBoundingClientRect():null;
  const cardRect=typeof el.getBoundingClientRect==='function'?el.getBoundingClientRect():null;
  const tipW=Number(readout.offsetWidth)||0;
  if(plotRect&&plotRect.width>0&&tipW>0){
   const anchorX=slotRect&&slotRect.width>0?(slotRect.left+slotRect.width/2-plotRect.left):(pct/100)*plotRect.width;
   const minLeft=cardRect&&cardRect.width>0?Math.min(0,Math.max(-14,cardRect.left+10-plotRect.left)):0;
   const maxLeft=Math.max(minLeft,plotRect.width-tipW);
   const boxLeft=Math.max(minLeft,Math.min(maxLeft,anchorX-tipW/2));
   const arrowLeft=Math.max(8,Math.min(Math.max(8,tipW-8),anchorX-boxLeft));
   readout.classList?.add('is-measured');
   readout.style?.setProperty('--readout-left',boxLeft.toFixed(1)+'px');
   readout.style?.setProperty('--readout-arrow',arrowLeft.toFixed(1)+'px');
  }else{
   readout.classList?.remove('is-measured');
   readout.style?.setProperty('--readout-left',pct.toFixed(2)+'%');
   readout.style?.setProperty('--readout-arrow','50%');
  }
 }
 function setHourlyActiveIndex(idx){
  const el=$('loadHourly');
  if(!el)return;
  const next=Number.isInteger(idx)&&idx>=0&&idx<lastHourlyBuckets.length?idx:-1;
  if(next<0)return;
  const prev=activeHourlyIdx;
  activeHourlyIdx=next;
  activeHourlyTs=lastHourlyBuckets[next]?.hour??null;
  if(prev!==next){
   const slots=typeof el.querySelectorAll==='function'?el.querySelectorAll('.load-hourly-slot'):[];
   if(prev>=0&&slots[prev])slots[prev].classList?.remove('is-active');
   if(slots[next])slots[next].classList?.add('is-active');
  }
  const readout=$('loadHourlyReadout');
  if(readout){
   readout.innerHTML=formatHourlyReadout(lastHourlyBuckets[next],successRateIncludeCanceled);
   positionHourlyReadout(next);
  }
 }
 function hourlyIndexFromClientX(clientX){
  const el=$('loadHourly');
  const bars=typeof el?.querySelector==='function'?el.querySelector('.load-hourly-bars'):null;
  if(!bars||!lastHourlyBuckets.length||typeof bars.getBoundingClientRect!=='function')return -1;
  const rect=bars.getBoundingClientRect();
  if(!(rect.width>0))return -1;
  const ratio=(clientX-rect.left)/rect.width;
  return Math.max(0,Math.min(lastHourlyBuckets.length-1,Math.floor(ratio*lastHourlyBuckets.length)));
 }
 function renderLoadHourly(hourly,includeCanceled=successRateIncludeCanceled){
  const el=$('loadHourly');
  if(!el)return;
  const buckets=Array.isArray(hourly?.buckets)?hourly.buckets:[];
  if(!buckets.length){lastHourlyBuckets=[];activeHourlyIdx=-1;activeHourlyTs=null;el.hidden=true;return;}
  el.hidden=false;
  lastHourlyBuckets=buckets;
  if(activeHourlyTs!=null){
   const matched=buckets.findIndex(b=>b?.hour===activeHourlyTs);
   if(matched>=0)activeHourlyIdx=matched;
   else if(activeHourlyIdx>=0)activeHourlyIdx=Math.min(activeHourlyIdx,buckets.length-1);
   if(activeHourlyIdx>=0)activeHourlyTs=buckets[activeHourlyIdx]?.hour??null;
  }else if(activeHourlyIdx>=buckets.length){
   activeHourlyIdx=buckets.length-1;
  }
  const {tzName,tzLabel}=resolveHourlyTimezone(hourly);
  lastHourlyTzName=tzName;
  lastHourlyTzLabel=tzLabel;
  const key=JSON.stringify([includeCanceled,tzName,tzLabel,buckets]);
  const changed=keys.get('loadHourly')!==key;
  html('loadHourly',key,()=>{
   const last=buckets[buckets.length-1],first=buckets[0];
   const curEval=evaluateHourlyBucket(last,includeCanceled);
   const curText=curEval.denominator>0?curEval.text:'暂无';
   const bars=buckets.map((b,idx)=>{
    const evald=evaluateHourlyBucket(b,includeCanceled);
    const isCurrent=idx===buckets.length-1;
    const isActive=idx===activeHourlyIdx;
    const barH=evald.denominator>0?Math.max(0,Math.min(100,Math.round(evald.pct*10)/10)):0;
    const fill=evald.denominator>0?`<span class="load-hourly-fill tone-${evald.tone}${barH===0?' is-zero':''}" style="--bar-h:${barH}%"></span>`:'';
    return `<span class="load-hourly-slot${isCurrent?' is-current':''}${isActive?' is-active':''}" data-hourly-idx="${idx}">${fill}</span>`;
   }).join('');
   const hasActive=activeHourlyIdx>=0&&activeHourlyIdx<buckets.length;
   const readoutHtml=hasActive?formatHourlyReadout(buckets[activeHourlyIdx],includeCanceled,tzName):'';
   const hourlyTitle=(includeCanceled?'近72小时每小时成功率（含取消） · ':'近72小时每小时成功率（不含取消） · ')+tzLabel;
   const summaryLabel=`${hourlyTitle}，当前小时成功率 ${curText}`;
   return `<div class="load-hourly-head"><strong>${esc(hourlyTitle)}</strong><span class="load-hourly-current">当前小时成功率 <b class="hourly-val tone-${curEval.tone}">${esc(curText)}</b></span></div><div class="load-hourly-chart"><div class="load-hourly-yaxis" aria-hidden="true"><span class="yaxis-mark yaxis-75">75%</span><span class="yaxis-mark yaxis-60">60%</span></div><div class="load-hourly-plot"><div id="loadHourlyReadout" class="load-hourly-readout" aria-live="polite"${hasActive?'':' hidden'}>${readoutHtml}</div><div class="load-hourly-guides" aria-hidden="true"><i class="guide-line guide-75"></i><i class="guide-line guide-60"></i></div><div class="load-hourly-bars" role="img" aria-label="${esc(summaryLabel)}">${bars}</div></div></div><div class="load-hourly-axis"><span>${esc(formatTZHour(first?.hour||0,tzName))}</span><span class="axis-mid axis-48h">48h 前</span><span class="axis-mid axis-24h">24h 前</span><span>当前 ${esc(formatTZParts(last?.hour||0,tzName).hour)}:00</span></div><div class="load-hourly-foot"><div class="load-hourly-legend" aria-hidden="true"><span class="legend-item"><i class="legend-dot tone-high"></i>≥75%</span><span class="legend-item"><i class="legend-dot tone-mid"></i>60%–75%</span><span class="legend-item"><i class="legend-dot tone-low"></i>&lt;60%</span><span class="legend-item"><i class="legend-dot tone-empty"></i>无请求</span></div></div>`;
  });
  if(changed&&activeHourlyIdx>=0)positionHourlyReadout(activeHourlyIdx);
 }
 const loadHourlyEl=$('loadHourly');
 if(loadHourlyEl){
  const updateFromEvent=e=>{
   const slot=typeof e.target?.closest==='function'?e.target.closest('[data-hourly-idx]'):null;
   if(slot&&e.pointerType!=='touch'){
    const raw=slot.dataset?.hourlyIdx??(typeof slot.getAttribute==='function'?slot.getAttribute('data-hourly-idx'):'');
    const idx=Number(raw);
    if(Number.isInteger(idx)&&idx>=0){setHourlyActiveIndex(idx);return;}
   }
   if(typeof e.clientX==='number')setHourlyActiveIndex(hourlyIndexFromClientX(e.clientX));
  };
  loadHourlyEl.addEventListener('pointerdown',e=>{
   const inBars=typeof e.target?.closest==='function'&&e.target.closest('.load-hourly-plot');
   if(!inBars)return;
   hourlyScrubbing=true;
   if(e.pointerType==='touch'&&e.pointerId!=null&&typeof loadHourlyEl.setPointerCapture==='function'){
    try{loadHourlyEl.setPointerCapture(e.pointerId);}catch(_){}
   }
   updateFromEvent(e);
  });
  loadHourlyEl.addEventListener('pointermove',e=>{
   if(e.pointerType==='touch'&&!hourlyScrubbing)return;
   const inBars=typeof e.target?.closest==='function'&&e.target.closest('.load-hourly-plot');
   if(!inBars&&!hourlyScrubbing)return;
   updateFromEvent(e);
  });
  const endHourlyScrub=()=>{hourlyScrubbing=false;};
  loadHourlyEl.addEventListener('pointerup',endHourlyScrub);
  loadHourlyEl.addEventListener('pointercancel',endHourlyScrub);
  window.addEventListener('pointerup',endHourlyScrub);
  window.addEventListener('pointercancel',endHourlyScrub);
  window.addEventListener('resize',()=>{if(activeHourlyIdx>=0)positionHourlyReadout(activeHourlyIdx);});
 }

 function renderLeaderboard(lb){
  if(!$('leaderboard'))return;
  if(!lb){html('leaderboard','empty','<p class="hint">本日暂无调用统计排行数据。</p>');return;}
  const boards=[
   {title:'🏆 成功调用榜',sub:'本日成功完成的请求次数最多',rows:lb.winners||[],val:r=>`成功 ${number(r.success)} 次`,valCls:'val-gold',barTone:'bar-gold',score:r=>Number(r.success||0),meta:r=>`使用最多的模型 ${r.most_used_model||'-'}`},
   {title:'🔄 限流重试榜',sub:'本日触发上游 429 限流次数最多',rows:lb.rate_limits||[],val:r=>`429共 ${number(r.total_429)} 次`,valCls:'val-red',barTone:'bar-red',score:r=>Number(r.total_429||0),meta:r=>`共 ${number(r.requests)} 个请求 · 单次最高 429 为 ${number(r.max_single_429)} 次 · 最久等待 ${truncateSeconds(r.max_wait_ms||0)} · 累计等待 ${truncateSeconds(r.total_wait_ms||0)}`},
   {title:'⚡ 最快响应榜',sub:'本日成功完成的请求中首包响应最快',rows:lb.fastest||[],val:r=>`首包 ${seconds(r.first_ms)}`,valCls:'val-green',barTone:'bar-green',inverse:true,score:r=>Number(r.first_ms||0),meta:r=>`当次使用的模型 ${r.model||'-'}`},
   {title:'⏱️ 最长耗时榜',sub:'本日成功完成的请求中单次总耗时最长',rows:lb.hardest||[],val:r=>`耗时 ${truncateSeconds(r.max_total_ms||0)}`,valCls:'val-gold',barTone:'bar-gold',score:r=>Number(r.max_total_ms||0),meta:r=>`累计耗时 ${truncateSeconds(r.total_ms_sum||0)}`},
   {title:'💰 累计消耗榜',sub:'本日累计调用花费最高',rows:lb.spending||[],val:r=>cost({usd:r.cost_usd,cny:r.cost_cny}),valCls:'val-blue',barTone:'bar-blue',score:r=>Number(r.cost_usd||0),meta:r=>`单次最高花费 ${cost({usd:r.max_cost_usd,cny:r.max_cost_cny})}`}
  ];
  const hasAny=boards.some(b=>b.rows.length>0);
  const key=JSON.stringify([currentLbTab,currentLbPage,lb,Array.from(personalDisplayNames)]);
  if(!hasAny){html('leaderboard',key,'<p class="hint">本日暂无可用统计数据。</p>');return;}
  const offset=currentLbPage===1?5:0;
  html('leaderboard',key,()=>boards.map((b,bIdx)=>{
   const scores=(b.rows||[]).map(r=>b.score(r)).filter(v=>Number.isFinite(v)&&v>0);
   const best=scores.length?(b.inverse?Math.min(...scores):Math.max(...scores)):0;
   const pctFor=r=>{const s=b.score(r);if(!(s>0&&best>0))return 0;const ratio=b.inverse?(best/s):(s/best);return Math.max(6,Math.min(100,Math.round(ratio*1000)/10));};
   const pageRows=(b.rows||[]).slice(offset,offset+5);
   const rangeControls=`<div class="lb-range-switch" role="group" aria-label="排行榜名次范围"><button type="button" class="btn ghost btn-sm${currentLbPage===0?' active':''}" data-lbpage="0" aria-pressed="${currentLbPage===0?'true':'false'}">1–5 名</button><button type="button" class="btn ghost btn-sm${currentLbPage===1?' active':''}" data-lbpage="1" aria-pressed="${currentLbPage===1?'true':'false'}">6–10 名</button></div>`;
   return `<div class="lb-board${bIdx===currentLbTab?'':' hidden'}" data-lb-board="${bIdx}"><div class="lb-board-head"><div><div class="lb-board-title">${esc(b.title)}</div><div class="lb-board-sub">${esc(b.sub)}</div></div>${rangeControls}</div>${pageRows.length?`<ol class="lb-list">${pageRows.map((r,idx)=>{const rank=offset+idx+1,me=isMeName(r.username);return `<li class="lb-row${me?' is-me':''} ${b.barTone}" style="--lb-pct:${pctFor(r)}%" data-rank="${rank}"><span class="lb-rank">${rank}</span><div class="lb-main"><div class="lb-user">${esc(r.username||'匿名用户')}</div>${b.meta?`<div class="lb-meta">${esc(b.meta(r))}</div>`:''}</div><div class="lb-val ${b.valCls}">${esc(b.val(r))}</div></li>`;}).join('')}</ol>`:'<p class="hint" style="margin:8px 0">暂无上榜记录</p>'}</div>`;
  }).join(''));
 }

 function updatePaginationUI(data){
  historyTotal=Number(data.history_total??(data.history?data.history.length:0));
  if(data.history_page)historyPage=Number(data.history_page)||1;
  const totalPages=Math.max(1,Math.ceil(historyTotal/historyLimit));
  if(historyPage>totalPages)historyPage=totalPages;
  if($('historyTotal'))$('historyTotal').textContent=`近24h共 ${number(historyTotal)} 条`;
  if($('historyPageInfo'))$('historyPageInfo').textContent=`第 ${historyPage} / ${totalPages} 页`;
  if($('historyFirst'))$('historyFirst').disabled=historyPage<=1;
  if($('historyPrev'))$('historyPrev').disabled=historyPage<=1;
  if($('historyNext'))$('historyNext').disabled=historyPage>=totalPages;
 if($('historyLast'))$('historyLast').disabled=historyPage>=totalPages;
 }

 function fallbackPublicNotice(origin){
  const clean=String(origin||'').replace(/\/+$/,'');
  const statusUrl=clean?clean+'/status':'/status';
  const credentialsUrl=clean?clean+'/credentials':'/credentials';
  return statusUrl+'\nGemini Platform Proxy 在线代理服务，支持多节点自动轮换、多 Key 轮询与流式抗截断。\n请求遇到 429 限流时将按服务端当前调度与重试策略自动重试，本服务不保存你的 Google API Key。\n请前往 '+credentialsUrl+' 生成客户端接入配置，并在 '+statusUrl+' 查看实时状态。';
 }
 function updateNoticeContent(appearance){
  const body=$('noticeModalBody');
  if(!body)return;
  const raw=typeof appearance?.credential_notice==='string'?appearance.credential_notice.trim():'';
  const origin=(typeof window!=='undefined'&&window.location&&window.location.origin)||'';
  const defaultText=typeof getDefaultPublicNotice==='function'?getDefaultPublicNotice(origin):fallbackPublicNotice(origin);
  body.innerHTML=noticeLinks(raw||defaultText);
 }
 function noticeLinks(text){
  return text
   .split(/(https?:\/\/[^\s<>"'，。；、！？（）]+)/gi)
   .map((part,index)=>{
    if(index%2===0)return esc(part);
    const url=part.replace(/[.,;!?)}\]]+$/,'');
    return `<a href="${esc(url)}">${esc(url)}</a>${esc(part.slice(url.length))}`;
   }).join('');
 }
 updateNoticeContent({credential_notice:statusGate.credential_notice});

 function applyPublicFeatures(features){
  if(!features||typeof features!=='object')return;
  if(typeof features.credentials_page==='boolean'){
   const showCred=features.credentials_page;
   const navLink=$('navCredentialsLink');
   if(navLink)navLink.hidden=!showCred;
   if(typeof document.querySelectorAll==='function'){
    document.querySelectorAll('a[href="/credentials"]').forEach(el=>{el.hidden=!showCred;});
   }
  }
  if(typeof features.personal_stats==='boolean'){
   personalStatsEnabled=features.personal_stats;
   const card=$('personalCard');
   if(card)card.hidden=!personalStatsEnabled;
   if(!personalStatsEnabled&&personalController){personalController.abort();personalController=null;}
  }
 }

 function render(data){
  if(data.timezone||data.timezone_label)syncStatusTimezone(data.timezone,data.timezone_label);
  else if(data.hourly_success_72h&&(data.hourly_success_72h.timezone||data.hourly_success_72h.timezone_label))syncStatusTimezone(data.hourly_success_72h.timezone,data.hourly_success_72h.timezone_label);
  if(data.features)applyPublicFeatures(data.features);
  if(data.refresh)pauseWhenUnfocused=data.refresh.pause_when_unfocused===true;
  if(data.table_layout)applyTableLayout(data.table_layout);
  renderWinners(data);renderActive(data);$('updated').textContent='更新于 '+formatStatusTime(data.updated_at);
  if(!data.run)return;
  lastRenderData=data;
  const notice=typeof data.lobby_notice==='string'
   ?data.lobby_notice.split(/\r\n?|\n/).map(line=>line.trim()).filter(Boolean).join('\n')
   :'';
  const board=$('lobbyNotice');
  if(board){
   board.hidden=!notice;
   html('lobbyNoticeBody',notice,()=>noticeLinks(notice));
  }
  const run=data.run,policy=data.policy||{};
  if(data.appearance&&typeof document.documentElement!=='undefined'){
   const appearance=data.appearance,key=JSON.stringify(appearance);
   if(keys.get('appearance')!==key){
    const firstSync=!keys.has('appearance');
    const precomputed=firstSync&&typeof matchesServerTheme==='function'&&matchesServerTheme(appearance.background_image);
    keys.set('appearance',key);currentAppearanceSettings=appearance;updateNoticeContent(appearance);
    const style=document.documentElement.style;
    if(!precomputed&&style){
     if(appearance.font_size!==undefined)style.setProperty('--base-font-size',appearance.font_size);
     if(appearance.background_image!==undefined)style.setProperty('--bg-img',appearance.background_image);
     if(typeof applyThemeColorFromBg==='function')applyThemeColorFromBg(appearance.background_image);
    }else if(appearance.font_color_type==='specified'&&appearance.font_color&&typeof applySpecifiedThemeColor==='function'){
     applySpecifiedThemeColor(appearance.font_color);
    }
    if(style)applyAppearanceSliders(style,appearance);
   }
  }
  const isDirectOutbound=(data.outbound_mode||policy.outbound_mode)==='direct';
  metrics('load',[
   ['请求调度中',number(data.active_count??data.racing_count)],
   ['流式输出中',number(data.output_count)],
   isDirectOutbound?['出站模式','服务器直连']:['可用节点',number(data.available_nodes)]
  ]);
  const includeCanceled=resolveIncludeCanceled(data.success_rate_include_canceled);
  if(hasResolvedIncludeCanceled&&successRateIncludeCanceled!==includeCanceled)lastPersonalFetch=0;
  successRateIncludeCanceled=includeCanceled;
  hasResolvedIncludeCanceled=true;
  renderLoadHourly(data.hourly_success_72h,includeCanceled);
  renderRunMetrics('run',run,includeCanceled);
  renderRunMetrics('runToday',data.run_today||data.windows?.today||{},includeCanceled);
  renderRunMetrics('runYesterday',data.run_yesterday||data.windows?.yesterday||{},includeCanceled);
  $('period').textContent=run.since?'统计始于 '+formatStatusDateTime(run.since)+'（'+statusTimezoneLabel+'）；可在右侧切换不同时段概况。':'统计尚未初始化。';
  renderLeaderboard(data.leaderboard);
  const waitSec=v=>v!=null?v+' 秒':'-';
  const rules=[
   ['大厅状态',policy.enabled?'正在营业':'已经关门'],
   ['版本',policy.version||'-'],
   ['location',Array.isArray(policy.locations)&&policy.locations.length?policy.locations.join(', '):(policy.location||'global')],
   ['重试间隔',waitSec(policy.retry_interval_seconds)],
   ['触发更换节点的连续429次数',policy.switch_after_429!=null?policy.switch_after_429+' 次':'-'],
   ['流式无新数据超时',waitSec(policy.stream_idle_timeout_seconds)],
   ['非流式无新数据超时',waitSec(policy.response_idle_timeout_seconds)],
   ['流式传输期间超时',policy.winner_timeout_seconds>0?policy.winner_timeout_seconds+' 秒':'不限'],
   ['大厅容纳在途请求上限',policy.max_concurrent>0?policy.max_concurrent:'不限'],
   ['思考等级',policy.thinking_level||'沿用请求'],
   ['抗截断工具名',policy.tool_name||'-'],
   ['默认排队超时（仅流式）',waitSec(policy.attempt_wait_timeout_seconds)]
  ];
  if(Array.isArray(policy.model_queue_timeouts)){
   for(const item of policy.model_queue_timeouts){
    if(item&&item.model){
     rules.push([String(item.model)+' 排队超时（仅流式）',waitSec(item.seconds)]);
    }
   }
  }
  html('policy',JSON.stringify(rules),()=>rules.map(([label,value])=>`<div><span class="hint">${esc(label)}：</span>${esc(value)}${label==='思考等级'?'<small class="hint" style="display:block;font-size:12px">仅在请求本身未自带思考等级时进行指定。</small>':''}</div>`).join(''));
  updatePaginationUI(data);
  html('history',JSON.stringify([statusTimezone,layoutKey,data.history_columns,data.history,Array.from(personalDisplayNames)]),()=>table(data.history||[],data.history_columns||[],false,true,'history'));
  $('historyState').textContent=data.history_available?'':'历史查询暂不可用，稍后自动重试。';
 }

 const endedStatuses=new Set([
  '成功结束 (๑•̀ㅂ•́)و',
  '失败收场 (つд⊂)',
  '请求取消 (´-ω-`)',
  '出字取消 Σ(ﾟДﾟ)!!',
  INTERCEPT_LABEL,
  INTERCEPT_STATUS_LABEL,
  TIMEOUT_FINISH_LABEL,
  TIMEOUT_STATUS_LABEL,
 ]);
 function activeRowKey(row,idx){
  if(row&&typeof row._k==='string'&&row._k)return row._k;
  if(row&&typeof row.id==='string'&&row.id)return row.id;
  return '__idx_'+idx;
 }
 function advanceLocalActiveTimers(row,dt){
  if(!row||!(dt>0))return;
  const st=row.state||row.raw_status||'';
  const ended=(Number(row.finished_at)>0)||(row.finish_reason!=null)||endedStatuses.has(st);
  if(ended)return;
  if(typeof row.elapsed_ms==='number'&&Number.isFinite(row.elapsed_ms))row.elapsed_ms+=dt;
  const outputting=st==='输出中 (ﾉ>ω<)ﾉ';
  if(!outputting&&row.current_wait_ms!=null&&typeof row.current_wait_ms==='number'&&Number.isFinite(row.current_wait_ms))row.current_wait_ms+=dt;
  if(st==='酝酿中 (･ω･?)'&&row.brewing_ms!=null&&typeof row.brewing_ms==='number'&&Number.isFinite(row.brewing_ms))row.brewing_ms+=dt;
 }
 function applyStatusDelta(raw){
  if(!raw||typeof raw!=='object')return raw;
  const nextBoot=typeof raw.boot_id==='string'?raw.boot_id:'';
  const bootChanged=Boolean(nextBoot&&bootId&&nextBoot!==bootId);
  if(bootChanged){
   summaryRev=0;activeRev=0;lastUpdatedAt=0;lastFullData=null;
   activeRowsByKey=new Map();activeOrder=[];
   etagByUrl.clear();
   if(!raw.run)lastFull=0;
  }
  if(nextBoot)bootId=nextBoot;

  const prevUpdatedAt=lastUpdatedAt;
  const curUpdatedAt=Number(raw.updated_at);
  const dt=(prevUpdatedAt>0&&Number.isFinite(curUpdatedAt)&&curUpdatedAt>prevUpdatedAt)?(curUpdatedAt-prevUpdatedAt):0;
  if(Number.isFinite(curUpdatedAt)&&curUpdatedAt>0)lastUpdatedAt=curUpdatedAt;

  let merged=raw;
  if(raw.summary_unchanged){
   if(lastFullData)merged={...lastFullData,...raw};
   else summaryRev=0;
  }
  if(Number.isSafeInteger(raw.summary_rev)&&raw.summary_rev>0&&(!raw.summary_unchanged||lastFullData)){
   summaryRev=raw.summary_rev;
  }

  const colsChanged=Array.isArray(raw.active_columns);
  if(colsChanged)activeColumns=raw.active_columns;

  if(raw.delta===true){
   const upsertedKeys=new Set();
   if(Array.isArray(raw.removed)&&raw.removed.length){
    const removedSet=new Set(raw.removed);
    for(const k of removedSet)activeRowsByKey.delete(k);
    if(!Array.isArray(raw.order))activeOrder=activeOrder.filter(k=>!removedSet.has(k));
   }
   if(Array.isArray(raw.upserts)){
    for(let i=0;i<raw.upserts.length;i++){
     const incoming=raw.upserts[i];
     if(!incoming||typeof incoming!=='object')continue;
     const k=activeRowKey(incoming,i);
     const existing=activeRowsByKey.get(k);
     activeRowsByKey.set(k,(existing&&!colsChanged)?{...existing,...incoming}:{...incoming});
     upsertedKeys.add(k);
     if(!Array.isArray(raw.order)&&!activeOrder.includes(k))activeOrder.push(k);
    }
   }
   if(dt>0){
    for(const [k,row] of activeRowsByKey.entries()){
     if(!upsertedKeys.has(k))advanceLocalActiveTimers(row,dt);
    }
   }
   if(Array.isArray(raw.order)){
    activeOrder=raw.order.filter(k=>activeRowsByKey.has(k));
   }else{
    activeOrder=activeOrder.filter(k=>activeRowsByKey.has(k));
   }
   if(activeOrder.length<activeRowsByKey.size){
    const seen=new Set(activeOrder);
    for(const k of activeRowsByKey.keys())if(!seen.has(k))activeOrder.push(k);
   }
   merged={...merged,active:activeOrder.map(k=>({...activeRowsByKey.get(k)})),active_columns:activeColumns};
  }else if(Array.isArray(raw.active)){
   activeRowsByKey=new Map();
   activeOrder=[];
   for(let i=0;i<raw.active.length;i++){
    const row=raw.active[i];
    if(!row||typeof row!=='object')continue;
    const k=activeRowKey(row,i);
    activeRowsByKey.set(k,{...row});
    activeOrder.push(k);
   }
   merged={...merged,active:activeOrder.map(k=>({...activeRowsByKey.get(k)})),active_columns:colsChanged?raw.active_columns:activeColumns};
  }
  if(Number.isSafeInteger(raw.active_rev)&&raw.active_rev>0)activeRev=raw.active_rev;

  if(raw.run&&!raw.summary_unchanged){
   const {active:_a,active_columns:_ac,winners:_w,delta:_d,full_active:_fa,summary_unchanged:_su,upserts:_u,removed:_rm,order:_ord,...baseFull}=merged;
   lastFullData=baseFull;
  }else if(!merged.run&&lastRenderData){
   lastRenderData={...lastRenderData,active:merged.active,active_columns:merged.active_columns};
  }
  return merged;
 }
 function buildPollUrl(full){
  const params=[];
  if(!full)params.push('part=active');
  else if(historyPage!==1||historyLimit!==20){
   params.push('page='+historyPage);
   params.push('limit='+historyLimit);
  }
  if(bootId){
   params.push('boot='+encodeURIComponent(bootId));
   if(full&&summaryRev>0)params.push('srev='+summaryRev);
   if(activeRev>0)params.push('arev='+activeRev);
  }
  return params.length?'/status/data?'+params.join('&'):'/status/data';
 }
 async function parseStatusJSONSafe(response){
  try{
   if(typeof response.json==='function')return await response.json();
   if(typeof response.text==='function'){
    const raw=await response.text();
    return raw?JSON.parse(raw):null;
   }
  }catch(_){}
  return null;
 }
 function applyStatusAvatar(imgEl,fallbackEl,user){
  const label=pickStatusDiscordName(user)||'D';
  const initial=Array.from(label)[0]?Array.from(label)[0].toUpperCase():'D';
  if(fallbackEl){fallbackEl.textContent=initial;fallbackEl.hidden=false;}
  if(!imgEl)return;
  const safeURL=safeStatusAvatarURL(user?.avatar_url);
  if(safeURL){
   if(!imgEl.dataset||imgEl.dataset.boundAvatar!=='1'){
    if(!imgEl.dataset)imgEl.dataset={};
    imgEl.dataset.boundAvatar='1';
    if(typeof imgEl.addEventListener==='function'){
     imgEl.addEventListener('error',()=>{imgEl.hidden=true;if(fallbackEl)fallbackEl.hidden=false;});
     imgEl.addEventListener('load',()=>{imgEl.hidden=false;if(fallbackEl)fallbackEl.hidden=true;});
    }
   }
   imgEl.src=safeURL;
   imgEl.hidden=false;
   if(fallbackEl)fallbackEl.hidden=true;
  }else{
   imgEl.hidden=true;
   if(typeof imgEl.removeAttribute==='function')imgEl.removeAttribute('src');
   else imgEl.src='';
   if(fallbackEl)fallbackEl.hidden=false;
  }
 }
 function syncStatusGateHeaderVisibility(hideHeader){
  if(typeof document.querySelector!=='function')return;
  const headerEl=document.querySelector('.public-header');
  const mainEl=document.querySelector('main');
  if(headerEl)headerEl.hidden=Boolean(hideHeader);
  if(mainEl&&mainEl.classList){
   if(hideHeader)mainEl.classList.add('discord-gate-centered');
   else mainEl.classList.remove('discord-gate-centered');
  }
 }
 function applyStatusGateUI(){
  const gateCard=$('discordGateCard'),contentWrap=$('statusContent'),headerBadge=$('statusDiscordBadge');
  const liveControls=[$('liveBadge'),$('refresh'),$('pause')];
  if(statusGateLocked){
   syncStatusGateHeaderVisibility(statusGate.show_header_when_unauthenticated===false);
   if(contentWrap)contentWrap.hidden=true;
   if(headerBadge)headerBadge.hidden=true;
   for(const ctrl of liveControls)if(ctrl)ctrl.hidden=true;
   if(gateCard)gateCard.hidden=false;
   const info=resolveStatusGateReason(statusGate);
   const pill=$('discordGatePill'),reasonEl=$('discordGateReason'),noticeEl=$('discordGateNotice');
   if(pill){
    pill.textContent=info.badge;
    pill.className='discord-gate-pill'+(info.tone!=='info'?' tone-'+info.tone:'');
   }
   if(reasonEl){
    if(info.showReason&&info.detail){
     reasonEl.textContent=info.detail;
     reasonEl.className='discord-gate-reason'+(info.tone!=='info'?' tone-'+info.tone:'');
     reasonEl.hidden=false;
    }else{
     reasonEl.textContent='';
     reasonEl.className='discord-gate-reason';
     reasonEl.hidden=true;
    }
   }
   if(noticeEl){
    if(statusGate.custom_notice){noticeEl.textContent=statusGate.custom_notice;noticeEl.hidden=false;}
    else{noticeEl.textContent='';noticeEl.hidden=true;}
   }
   const acctBox=$('discordGateAccount');
   if(acctBox){
    if(statusGate.authenticated){
     acctBox.hidden=false;
     const name=pickStatusDiscordName(statusGate.user)||'已登录的 Discord 账号';
     const username=cleanGateStr(statusGate.user?.username);
     if($('discordGateDisplayName'))$('discordGateDisplayName').textContent=name;
     if($('discordGateUsername'))$('discordGateUsername').textContent=username?'@'+username:'';
     applyStatusAvatar($('discordGateAvatarImg'),$('discordGateAvatarFallback'),statusGate.user);
    }else{
     acctBox.hidden=true;
    }
   }
   const loginBtn=$('discordGateLoginBtn'),loginText=$('discordGateLoginText');
   if(loginBtn){
    const loginURL=safeStatusLoginURL(statusGate.login_url);
    if(info.isNotConfigured){
     if(typeof loginBtn.removeAttribute==='function')loginBtn.removeAttribute('href');
     else loginBtn.href='';
     setAttr(loginBtn,'aria-disabled','true');
     loginBtn.className='discord-login-btn is-disabled';
     if(loginText)loginText.textContent='暂不可用（等待管理员配置）';
    }else{
     loginBtn.href=loginURL;
     setAttr(loginBtn,'href',loginURL);
     if(typeof loginBtn.removeAttribute==='function')loginBtn.removeAttribute('aria-disabled');
     loginBtn.className='discord-login-btn';
     const isExpired=cleanGateStr(statusGate.reason_code).toLowerCase()==='expired';
     if(loginText)loginText.textContent=isExpired?'使用 Discord 续期代理密码':'使用 Discord 登录';
    }
   }
   return;
  }
  syncStatusGateHeaderVisibility(false);
  if(gateCard)gateCard.hidden=true;
  if(contentWrap)contentWrap.hidden=false;
  for(const ctrl of liveControls)if(ctrl)ctrl.hidden=false;
  if(headerBadge){
   if(statusGate.enabled&&statusGate.verified&&statusGate.user){
    const name=pickStatusDiscordName(statusGate.user)||'已验证成员';
    if($('statusDiscordLabel'))$('statusDiscordLabel').textContent='已验证: '+name;
    applyStatusAvatar($('statusDiscordAvatarImg'),$('statusDiscordAvatarFallback'),statusGate.user);
    headerBadge.hidden=false;
   }else{
    headerBadge.hidden=true;
   }
  }
 }
 function enterRuntimeDiscordGate(errObj){
  statusGateLocked=true;
  const nextCode=cleanGateStr(errObj?.reason_code)||'session_expired';
  const nextMsg=cleanGateStr(errObj?.message)||'当前 Discord 验证会话已失效，请重新登录验证后继续查看实时状态大厅。';
  const nextShowHeader=typeof errObj?.show_header_when_unauthenticated==='boolean'
   ?errObj.show_header_when_unauthenticated
   :statusGate.show_header_when_unauthenticated;
  statusGate={...statusGate,enabled:true,required:true,verified:false,show_header_when_unauthenticated:nextShowHeader,reason_code:nextCode,reason:nextMsg};
  stop();
  if(personalController){personalController.abort();personalController=null;}
  if(personalRefreshTimer){clearTimeout(personalRefreshTimer);personalRefreshTimer=null;}
  personalRefreshNextAt=0;
  applyStatusGateUI();
 }
 async function performStatusDiscordLogout(btn,feedbackEl){
  if(btn&&btn.disabled)return;
  const prevText=btn?btn.textContent:'';
  if(btn){btn.disabled=true;btn.textContent='退出中…';}
  if(feedbackEl)feedbackEl.textContent='';
  try{
   const response=await fetch('/auth/discord/logout',{method:'POST',credentials:'same-origin',cache:'no-store'});
   if(!response.ok){
    const errData=await parseStatusJSONSafe(response);
    throw Error(cleanGateStr(errData?.error?.message)||'退出登录失败（HTTP '+response.status+'）');
   }
   statusGate={...statusGate,authenticated:false,verified:false,user:null,reason_code:'not_logged_in',reason:''};
   statusGateLocked=Boolean(statusGate.required);
   if(statusGateLocked)stop();
   if(typeof window!=='undefined'&&window.location&&typeof window.location.reload==='function'){
    window.location.reload();
   }else{
    applyStatusGateUI();
   }
  }catch(err){
   if(btn){btn.disabled=false;btn.textContent=prevText;}
   const msg=err&&err.message?err.message:'退出登录失败，请稍后重试';
   if(feedbackEl)feedbackEl.textContent=msg;
   else if($('message')){$('message').textContent=msg;$('message').className='error';}
  }
 }
 if($('discordGateLoginBtn')){
  $('discordGateLoginBtn').addEventListener('click',e=>{
   const btn=$('discordGateLoginBtn');
   if(String(btn.className||'').includes('is-disabled')||(typeof btn.getAttribute==='function'&&btn.getAttribute('aria-disabled')==='true')){
    e.preventDefault();
   }
  });
 }
 if($('discordGateLogoutBtn'))$('discordGateLogoutBtn').addEventListener('click',()=>performStatusDiscordLogout($('discordGateLogoutBtn'),$('discordGateFeedback')));
 if($('statusDiscordLogoutBtn'))$('statusDiscordLogoutBtn').addEventListener('click',()=>performStatusDiscordLogout($('statusDiscordLogoutBtn'),null));
 applyStatusGateUI();

 function stop(){generation++;clearTimeout(timer);timer=null;if(controller){controller.abort();controller=null;}}
 async function poll(current){
  timer=null;
  if(current!==generation||paused||statusGateLocked||!focused())return;
  renderWinners({});const request=new AbortController();controller=request;const full=!lastFull||Date.now()-lastFull>=5000;
  const reqUrl=buildPollUrl(full);
  try{
   const hb=viewerHeartbeat();
   const cachedEtag=etagByUrl.get(reqUrl);
   let headers=hb?{...hb}:undefined;
   if(cachedEtag){headers=headers||{};headers['If-None-Match']=cachedEtag;}
   const response=await fetch(reqUrl,{signal:request.signal,credentials:statusFetchCredentials(),cache:'no-cache',headers});
   if(current!==generation)return;
   const respEtag=typeof response.headers?.get==='function'?response.headers.get('ETag'):'';
   if(response.status===304){
    if(hb)nextViewerHeartbeat=Date.now()+10000;
    if(respEtag){if(etagByUrl.size>=16)etagByUrl.clear();etagByUrl.set(reqUrl,respEtag);}
    $('updated').textContent='更新于 '+formatStatusTime(Date.now());
    if(full){lastFull=Date.now();if(personalStatsEnabled&&personalQueries.length&&Date.now()-lastPersonalFetch>=15000)fetchPersonal({silent:true});}
    $('message').textContent='';$('message').className='hint';
    return;
   }
   if(response.status===401||response.status===403){
    const errData=await parseStatusJSONSafe(response);
    if(current!==generation)return;
    if(errData?.error?.code==='discord_auth_required'){
     enterRuntimeDiscordGate(errData.error);
     return;
    }
   }
   if(!response.ok)throw Error('统计暂不可用（HTTP '+response.status+'）');
   if(respEtag){if(etagByUrl.size>=16)etagByUrl.clear();etagByUrl.set(reqUrl,respEtag);}
   const raw=await response.json();
   if(current!==generation)return;
   if(hb)nextViewerHeartbeat=Date.now()+10000;
   const data=applyStatusDelta(raw);
   render(data);if(full){lastFull=Date.now();if(personalStatsEnabled&&personalQueries.length&&Date.now()-lastPersonalFetch>=15000)fetchPersonal({silent:true});}$('message').textContent='';$('message').className='hint';
  }
  catch(error){if(current===generation&&error.name!=='AbortError'){$('message').textContent=error.message;$('message').className='error';}}
  finally{if(controller===request)controller=null;if(current===generation&&!paused&&!statusGateLocked&&focused())timer=setTimeout(()=>poll(current),1000);}
 }

 // Cosmetic acknowledgment only: this button deliberately does not schedule network work.
 $('refresh').addEventListener('click',()=>{$('refresh').textContent='已刷新';setTimeout(()=>{$('refresh').textContent='立即刷新';},600);});
 $('pause').addEventListener('click',()=>{if(statusGateLocked)return;paused=!paused;stop();$('pause').textContent=paused?'恢复刷新':'暂停刷新';if($('liveDot'))$('liveDot').className=paused?'live-dot paused':'live-dot';if(!paused){summaryRev=0;etagByUrl.clear();lastFull=0;poll(generation);}});

 // Notice modal on /status (auto-popup unless dismissed via gpp_status_notice_hide, plus manual trigger)
 const noticeModal=$('noticeModal'),noticeDontShow=$('noticeDontShowAgain');
 const noticeInitialHidden=readStatusNoticeHidden();
 if(noticeDontShow)noticeDontShow.checked=noticeInitialHidden;
 const syncStatusNoticeDismiss=()=>{if(noticeDontShow)saveStatusNoticeHidden(Boolean(noticeDontShow.checked));};
 const showNotice=()=>{if(!noticeModal)return;noticeModal.classList?.remove('hidden');noticeModal.className='notice-modal-backdrop';noticeModal.hidden=false;noticeModal.removeAttribute?.('hidden');};
 const hideNotice=()=>{syncStatusNoticeDismiss();if(!noticeModal)return;noticeModal.classList?.add('hidden');noticeModal.className='notice-modal-backdrop hidden';noticeModal.hidden=true;noticeModal.setAttribute?.('hidden','');};
 if(!noticeInitialHidden&&!statusGateLocked)showNotice();else if(noticeModal&&!noticeModal.hidden){noticeModal.classList?.add('hidden');noticeModal.className='notice-modal-backdrop hidden';noticeModal.hidden=true;noticeModal.setAttribute?.('hidden','');}
 if(noticeDontShow)noticeDontShow.addEventListener('change',syncStatusNoticeDismiss);
 if($('openNoticeBtn'))$('openNoticeBtn').addEventListener('click',showNotice);
 if($('closeNoticeBtn'))$('closeNoticeBtn').addEventListener('click',hideNotice);
 if($('closeNoticeTop'))$('closeNoticeTop').addEventListener('click',hideNotice);
 if(noticeModal)noticeModal.addEventListener('click',e=>{if(e.target===noticeModal)hideNotice();});
 document.addEventListener('keydown',e=>{if(e.key==='Escape'&&noticeModal&&!noticeModal.hidden)hideNotice();});

 // Row detail modal (Plan A: native <dialog>)
 const detailModal=$('rowDetailModal'),detailBody=$('rowDetailBody'),copyDetailBtn=$('copyRowDetailBtn');
 function formatDetailValue(row,column,columns=[]){
  if(column.kind==='finish'){
   const fin=resolveFinishReasonValue(row,column);
   if(!fin)return {html:'-',copy:'-',full:false};
   const tone=resolveFinishReasonTone(fin.label);
   const tag=`<span${tone?` class="finish-${tone}"`:''}>${esc(fin.label||'-')}</span>`;
   const detailStr=fin.detail?String(fin.detail):'';
   const body=detailStr?`${tag}<div class="detail-reason-raw">${esc(detailStr)}</div>`:tag;
   return {html:body,copy:detailStr?`${fin.label||''} (${detailStr})`:String(fin.label||'-'),full:Boolean(detailStr)};
  }
  const intercepted=isInterceptedRow(row);
  if(intercepted&&(column.id==='raw_status'||column.id==='state')){
   return {html:`<span class="pvp-state pvp-intercept">${esc(INTERCEPT_STATUS_LABEL)}</span>`,copy:INTERCEPT_STATUS_LABEL,full:false};
  }
  if(intercepted&&column.id==='result'){
   const tag=`<span class="pvp-state pvp-intercept">${esc(INTERCEPT_LABEL)}</span>`;
   const hasDetailCol=Array.isArray(columns)&&columns.some(c=>c.kind==='finish'||c.id==='error_reason');
   const summary=hasDetailCol?'':extractInterceptSummary(row);
   const body=summary?`${tag}<div class="detail-reason-raw">${esc(summary)}</div>`:tag;
   return {html:body,copy:summary?`${INTERCEPT_LABEL} (${summary})`:INTERCEPT_LABEL,full:Boolean(summary)};
  }
  const raw=row?.[column.id];
  if(raw==null||(column.kind==='time'&&!(Number(raw)>0)))return {html:'-',copy:'-',full:false};
  const text=cellText(row,column);
  const rendered=column.kind==='duration'||column.kind==='waiting'||column.kind==='time'||column.kind==='number'||column.kind==='boolean'||column.kind==='channel'||column.kind==='cost'||column.kind==='tps'||column.kind==='decimal'||['state','raw_status','outbound_mode','cache_hit_rate','thought_ratio','error_reason'].includes(column.id)?cell(row,column,columns):esc(text);
  const full=text.length>28||columnClass(column)==='col-detail'||columnClass(column)==='col-node';
  return {html:rendered,copy:text,full};
 }
 function openRowDetail(source,idx){
  const state=detailTableState[source];
  const row=state?.rows?.[idx],columns=state?.columns||[];
  if(!detailModal||!detailBody||!row||!columns.length)return;
  const items=[],lines=[];
  for(const column of columns){
   const formatted=formatDetailValue(row,column,columns),colLabel=displayColumnLabel(column);
   items.push(`<div class="detail-item${formatted.full?' detail-item-full':''}"><dt>${esc(colLabel)}</dt><dd>${formatted.html}</dd></div>`);
   lines.push(`${colLabel}：${formatted.copy}`);
  }
  currentDetailCopyText=lines.join('\n');
  detailBody.innerHTML=`<dl class="detail-grid">${items.join('')}</dl>`;
  if(typeof detailModal.showModal==='function'){
   if(!detailModal.open)detailModal.showModal();
  }else{
   detailModal.open=true;detailModal.hidden=false;
  }
 }
 function closeRowDetail(){
  if(!detailModal)return;
  if(typeof detailModal.close==='function'){
   if(detailModal.open)detailModal.close();
  }else{
   detailModal.open=false;detailModal.hidden=true;
  }
 }
 if(detailModal){
  if($('closeRowDetailTop'))$('closeRowDetailTop').addEventListener('click',closeRowDetail);
  if($('closeRowDetailBtn'))$('closeRowDetailBtn').addEventListener('click',closeRowDetail);
  if(copyDetailBtn)copyDetailBtn.addEventListener('click',async()=>{
   if(!currentDetailCopyText||typeof navigator==='undefined'||!navigator?.clipboard?.writeText)return;
   try{
    await navigator.clipboard.writeText(currentDetailCopyText);
    copyDetailBtn.textContent='已复制';
    setTimeout(()=>{copyDetailBtn.textContent='复制详情';},600);
   }catch(_){}
  });
  if(typeof HTMLDialogElement!=='undefined'&&!('closedBy' in HTMLDialogElement.prototype)){
   const outside=(e,dlg)=>{const r=dlg.getBoundingClientRect();return e.clientX<r.left||e.clientX>r.right||e.clientY<r.top||e.clientY>r.bottom;};
   let pressedOut=false;
   detailModal.addEventListener('pointerdown',e=>{pressedOut=outside(e,detailModal);});
   detailModal.addEventListener('pointerup',e=>{if(pressedOut&&outside(e,detailModal))closeRowDetail();});
  }
 }
 for(const containerId of ['active','history','personalHistory']){
  const container=$(containerId);
  if(!container)continue;
  const handleOpen=target=>{
   const tr=typeof target?.closest==='function'?target.closest('tr[data-detail-table]'):null;
   if(!tr)return false;
   const source=tr.dataset?.detailTable??(typeof tr.getAttribute==='function'?tr.getAttribute('data-detail-table'):'');
   const idx=Number(tr.dataset?.detailIdx??(typeof tr.getAttribute==='function'?tr.getAttribute('data-detail-idx'):-1));
   if(source&&Number.isInteger(idx)&&idx>=0){openRowDetail(source,idx);return true;}
   return false;
  };
  container.addEventListener('click',e=>{
   if(typeof window.getSelection==='function'&&String(window.getSelection()||'').trim())return;
   handleOpen(e.target);
  });
  container.addEventListener('keydown',e=>{
   if(e.key==='Enter'||e.key===' '){if(handleOpen(e.target))e.preventDefault();}
  });
 }

 // Leaderboard single-board switcher
 function selectLbTab(idx){
  currentLbTab=idx;
  for(let i=0;i<5;i++){
   const btn=$('lbTab'+i);
   if(btn){
    btn.className=i===idx?'btn ghost btn-sm active':'btn ghost btn-sm';
    setAttr(btn,'aria-selected',i===idx?'true':'false');
    if(i===idx&&typeof btn.scrollIntoView==='function')btn.scrollIntoView({block:'nearest',inline:'nearest'});
   }
  }
  document.querySelectorAll('[data-lb-board]').forEach(board=>{
   board.className=Number(board.dataset.lbBoard)===idx?'lb-board':'lb-board hidden';
  });
 }
 for(let i=0;i<5;i++){
  const btn=$('lbTab'+i);
  if(btn)btn.addEventListener('click',()=>selectLbTab(i));
 }
 if($('leaderboard'))$('leaderboard').addEventListener('click',e=>{
  const target=e&&e.target;
  const btn=target?(typeof target.closest==='function'?target.closest('[data-lbpage]'):(target.dataset&&target.dataset.lbpage!==undefined?target:null)):null;
  if(!btn)return;
  const nextPage=Number(btn.dataset.lbpage)===1?1:0;
  if(nextPage===currentLbPage)return;
  currentLbPage=nextPage;
  if(lastRenderData&&lastRenderData.leaderboard)renderLeaderboard(lastRenderData.leaderboard);
 });

 // History pagination controls
 function triggerHistoryPage(newPage){
  if(statusGateLocked)return;
  historyPage=Math.max(1,newPage);
  summaryRev=0;etagByUrl.clear();
  stop();lastFull=0;poll(generation);
 }
 if($('historyLimit'))$('historyLimit').addEventListener('change',()=>{historyLimit=Math.max(1,Number($('historyLimit').value)||20);triggerHistoryPage(1);});
 if($('historyFirst'))$('historyFirst').addEventListener('click',()=>triggerHistoryPage(1));
 if($('historyPrev'))$('historyPrev').addEventListener('click',()=>triggerHistoryPage(historyPage-1));
 if($('historyNext'))$('historyNext').addEventListener('click',()=>triggerHistoryPage(historyPage+1));
 if($('historyLast'))$('historyLast').addEventListener('click',()=>triggerHistoryPage(Math.max(1,Math.ceil(historyTotal/historyLimit))));

 // Three-tab switcher for Run Overview (today | yesterday | all)
 const runScopeTabs=[['today','runScopeToday','runTodayPanel'],['yesterday','runScopeYesterday','runYesterdayPanel'],['all','runScopeAll','runAllPanel']];
 function setRunScopeUI(scope,scroll=false){
  runScope=scope==='yesterday'||scope==='all'?scope:'today';
  for(const [k,btnId,panelId] of runScopeTabs){
   const active=k===runScope,btn=$(btnId),panel=$(panelId);
   if(btn){
    btn.className=active?'btn ghost btn-sm active':'btn ghost btn-sm';
    setAttr(btn,'aria-selected',active?'true':'false');
    if(scroll&&active&&typeof btn.scrollIntoView==='function')btn.scrollIntoView({block:'nearest',inline:'nearest'});
   }
   if(panel){
    panel.hidden=!active;
    panel.className=active?'overview-subpanel':'overview-subpanel hidden';
   }
  }
 }
 setRunScopeUI(runScope,false);
 for(const [idx,[scopeKey,btnId]] of runScopeTabs.entries()){
  const btn=$(btnId);
  if(!btn)continue;
  btn.addEventListener('click',()=>{
   if(runScope===scopeKey)return;
   setRunScopeUI(scopeKey,true);
  });
  btn.addEventListener('keydown',e=>{
   let target=-1;
   if(e.key==='ArrowRight')target=(idx+1)%runScopeTabs.length;
   else if(e.key==='ArrowLeft')target=(idx+runScopeTabs.length-1)%runScopeTabs.length;
   else if(e.key==='Home')target=0;
   else if(e.key==='End')target=runScopeTabs.length-1;
   if(target>=0){
    e.preventDefault();
    const [nextScope,nextBtnId]=runScopeTabs[target];
    setRunScopeUI(nextScope,true);
    const nextBtn=$(nextBtnId);
    if(nextBtn&&typeof nextBtn.focus==='function')nextBtn.focus();
   }
  });
 }

 // ── Personal status panel ──
 const secretInputPattern=/AQ\.[A-Za-z0-9_-]{8,}|AIza[A-Za-z0-9_-]{8,}|sk-[A-Za-z0-9_-]{8,}|^(?:vxe1|vpub1|vpriv1|vx1)\.|^bearer\s+/i;
 const parsePersonalQueries=raw=>cleanIdentityList(String(raw||'').split(/[\s,，、;；]+/),11);
 function validatePersonalQueries(list){
  if(!list.length)return '请至少输入一个 Project ID 或已绑定昵称';
  if(list.length>10)return '一次最多合并查询 10 个 Project ID 或昵称';
  for(const item of list){
   if(item.length>128)return '单个查询标识不能超过 128 个字符';
   if(secretInputPattern.test(item))return '请仅输入 Project ID 或已绑定昵称，切勿粘贴 Google Key 或代理密码';
  }
  return '';
 }
 function setPersonalMessage(text,tone=''){
  const el=$('personalMessage');
  if(!el)return;
  el.textContent=text||'';
  el.className=tone?'hint personal-message '+tone:'hint personal-message';
 }
 function applyPersonalDisplayNames(names){
  const next=new Set(Array.isArray(names)?names.map(v=>String(v??'').trim()).filter(Boolean):[]);
  const prevKey=Array.from(personalDisplayNames).join('\x00'),nextKey=Array.from(next).join('\x00');
  if(prevKey===nextKey)return;
  personalDisplayNames.clear();
  for(const n of next)personalDisplayNames.add(n);
  if(!lastRenderData)return;
  renderWinners({});
  renderActive(lastRenderData);
  renderLeaderboard(lastRenderData.leaderboard);
  html('history',JSON.stringify([statusTimezone,layoutKey,lastRenderData.history_columns,lastRenderData.history,Array.from(personalDisplayNames)]),()=>table(lastRenderData.history||[],lastRenderData.history_columns||[],false,true,'history'));
 }
 function setPersonalRangeUI(range){
  personalRange=range;
  const mapping={today:'pRangeToday',yesterday:'pRangeYesterday','7d':'pRange7d','30d':'pRange30d',all:'pRangeAll'};
  for(const [k,id] of Object.entries(mapping)){
   const btn=$(id),active=k===range;
   if(btn){
    btn.className=active?'btn ghost btn-sm active':'btn ghost btn-sm';
    setAttr(btn,'aria-selected',active?'true':'false');
    if(active&&typeof btn.scrollIntoView==='function')btn.scrollIntoView({block:'nearest',inline:'nearest'});
   }
  }
 }
 function updatePersonalPaginationUI(data){
  personalHistoryTotal=Number(data.history_total??(data.history?data.history.length:0));
  if(data.history_page)personalHistoryPage=Number(data.history_page)||1;
  const totalPages=Math.max(1,Math.ceil(personalHistoryTotal/personalHistoryLimit));
  if(personalHistoryPage>totalPages)personalHistoryPage=totalPages;
  if($('personalHistoryTotal'))$('personalHistoryTotal').textContent=`共 ${number(personalHistoryTotal)} 条`;
  if($('personalHistPageInfo'))$('personalHistPageInfo').textContent=`第 ${personalHistoryPage} / ${totalPages} 页`;
  if($('personalHistFirst'))$('personalHistFirst').disabled=personalHistoryPage<=1;
  if($('personalHistPrev'))$('personalHistPrev').disabled=personalHistoryPage<=1;
  if($('personalHistNext'))$('personalHistNext').disabled=personalHistoryPage>=totalPages;
  if($('personalHistLast'))$('personalHistLast').disabled=personalHistoryPage>=totalPages;
 }
 function renderPersonalRanks(ranks){
  const el=$('personalRanks');
  if(!el)return;
  const r=ranks||{},w=r.winners||{},rl=r.rate_limits||{},f=r.fastest||{},h=r.hardest||{},sp=r.spending||{};
  const rankText=item=>item.rank>0?`第 ${number(item.rank)} / ${number(item.total)} 名`:'本日未上榜';
  const cards=[
   {title:'🏆 成功调用榜',item:w,val:`成功 ${number(w.success||0)} 次`,note:w.most_used_model?`使用 ${w.most_used_model} 最多`:'本日暂无成功记录'},
   {title:'🔄 限流重试榜',item:rl,val:`429共 ${number(rl.total_429||0)} 次`,note:`共 ${number(rl.requests||0)} 次 · 单次最高 ${number(rl.max_single_429||0)} 次 · 累计等待 ${truncateSeconds(rl.total_wait_ms||0)}`},
   {title:'⚡ 最快响应榜',item:f,val:f.first_ms>0?seconds(f.first_ms):'-',note:f.model?`使用 ${f.model} 达成`:'本日暂无首包记录'},
   {title:'⏱️ 最长耗时榜',item:h,val:h.max_total_ms>0?truncateSeconds(h.max_total_ms):'-',note:`累计耗时 ${truncateSeconds(h.total_ms_sum||0)}`},
   {title:'💰 累计消耗榜',item:sp,val:cost({usd:sp.cost_usd,cny:sp.cost_cny}),note:sp.cost_usd!=null?'累计花费':'暂无计费数据'}
  ];
  html('personalRanks',JSON.stringify(cards),()=>cards.map(c=>`<div class="personal-rank-item${c.item.rank>0?' ranked':''}"><div class="personal-rank-top"><span>${esc(c.title)}</span><span class="personal-rank-pos">${esc(rankText(c.item))}</span></div><div class="personal-rank-val">${esc(c.val)}</div><div class="personal-rank-note">${esc(c.note)}</div></div>`).join(''));
 }
 function renderPersonalModels(models,includeCanceled=true){
  const list=Array.isArray(models)?models:[];
  const key=JSON.stringify([includeCanceled,list]);
  html('personalModels',key,()=>{
   if(!list.length)return '<p class="hint">该时段暂无模型调用记录</p>';
   const hasIntercepted=list.some(m=>Number(m?.intercepted||0)>0);
   const rateHeader=successRateLabel(includeCanceled);
   const interceptedTh=hasIntercepted?`<th>${INTERCEPT_LABEL}</th>`:'';
   return `<table><thead><tr><th>模型</th><th>请求数</th>${interceptedTh}<th>${esc(rateHeader)}</th><th>输入 Token</th><th>输出 Token</th><th>思考 Token</th><th>花费</th><th>平均首包耗时</th><th>平均 TPS</th><th>累计 429</th></tr></thead><tbody>${list.map(m=>{const req=Number(m.requests||0),mRate=computeSuccessRate(req,m.success,m.canceled,includeCanceled),mInt=Math.max(0,Number(m.intercepted||0));const interceptedTd=hasIntercepted?`<td class="col-number">${mInt>0?`<span class="intercept-count">${esc(number(mInt))}</span>`:esc(number(0))}</td>`:'';return `<tr><td class="personal-model-name">${esc(m.model||'-')}</td><td class="col-number">${esc(number(req))}</td>${interceptedTd}<td class="col-number">${esc(mRate.text)}</td><td class="col-number">${esc(number(m.prompt_tokens||0))}</td><td class="col-number">${esc(number(m.output_tokens||0))}</td><td class="col-number">${esc(number(m.thought_tokens||0))}</td><td class="col-cost">${esc(cost({usd:m.cost_usd,cny:m.cost_cny}))}</td><td class="col-number">${esc(seconds(m.avg_first_ms||0))}</td><td class="col-number">${esc(m.avg_tps==null?'-':Number(m.avg_tps).toFixed(2))}</td><td class="col-number">${esc(number(m.total_429||0))}</td></tr>`;}).join('')}</tbody></table>`;
  });
 }
 function renderPersonalData(data){
  if(data.timezone||data.timezone_label)syncStatusTimezone(data.timezone,data.timezone_label);
  applyPersonalDisplayNames(data.display_names);
  const badge=$('personalBadge');
  if(badge){
   const count=Number(data.merged_count||0);
   badge.hidden=count<=0;
   if(count>0)badge.textContent=`识别到 ${number(count)} 项`;
  }
  const tags=$('personalTags'),ids=Array.isArray(data.identities)?data.identities:[];
  if(tags){
   tags.hidden=!ids.length;
   html('personalTags',JSON.stringify(ids),()=>ids.map(item=>{
    const sub=item.nickname&&item.nickname!==item.label?`<span class="personal-tag-sub">昵称：${esc(item.nickname)}</span>`:'';
    return `<span class="personal-tag${sub?' has-sub':''}"><span class="personal-tag-main"><span>${esc(item.label)}</span><span class="personal-tag-kind">${esc(item.matched_by==='nickname'?'昵称':'项目ID')}</span></span>${sub}</span>`;
   }).join(''));
  }
  const empty=$('personalEmpty'),body=$('personalBody'),headActions=$('personalHeadActions');
  if(!data.found){
   if(empty)empty.hidden=false;
   if(body){body.hidden=true;body.className='personal-body hidden';}
   if(headActions)headActions.hidden=false;
   if($('personalUpdated'))$('personalUpdated').textContent='';
   const warns=Array.isArray(data.warnings)&&data.warnings.length?data.warnings.join('；'):'未匹配到可查询的身份';
   setPersonalMessage(warns,'warning');
   return;
  }
  if(empty)empty.hidden=true;
  if(body){body.hidden=false;body.className='personal-body';}
  if(headActions)headActions.hidden=false;
  if(Array.isArray(data.warnings)&&data.warnings.length)setPersonalMessage(data.warnings.join('；'),'warning');
  else setPersonalMessage('');

  const periodMap={
   today:data.since_ms?'本日统计始于 '+formatStatusDateTime(data.since_ms)+'（'+statusTimezoneLabel+'）':'本日统计（'+statusTimezoneLabel+'）',
   yesterday:(data.since_ms&&data.until_ms)?'昨日统计（'+formatStatusDateTime(data.since_ms)+' 至 '+formatStatusDateTime(data.until_ms)+' · '+statusTimezoneLabel+'）':'上一完整统计日（'+statusTimezoneLabel+' 前一日早 8 点至今日早 8 点）',
   '7d':'最近 7 天内完成的请求',
   '30d':'最近 30 天内完成的请求',
   all:'保留期内的全部历史请求'
  };
  if($('personalPeriod'))$('personalPeriod').textContent=periodMap[data.range]||periodMap.today;
  if($('personalUpdated'))$('personalUpdated').textContent='更新于 '+formatStatusTime(data.updated_at||Date.now());

  renderPersonalRanks(data.today_ranks);

  const includeCanceled=resolveIncludeCanceled(data.success_rate_include_canceled);
  const s=data.summary||{},req=Number(s.requests||0),ok=Number(s.success||0),errs=Number(s.errors||0),can=Number(s.canceled||0),intercepted=Math.max(0,Number(s.intercepted||0)),prompt=Number(s.prompt_tokens||0),cached=Number(s.cached_tokens||0);
  const rate=computeSuccessRate(req,ok,can,includeCanceled);
  const reqNote=intercepted>0?'另请求非法 '+number(intercepted)+' 条':null;
  const failItem=includeCanceled
   ?['失败（含取消）',number(errs),'其中取消 '+number(can)+' 条']
   :['失败（不含取消）',number(Math.max(0,errs-can)),'另取消 '+number(can)+' 条'];
  metrics('personalMetrics',[
   ['请求次数',number(req),reqNote],
   ['成功',number(ok)],
   failItem,
   [successRateLabel(includeCanceled),rate.text],
   ['累计输入token',number(prompt)],
   ['累计输出token',number(s.output_tokens||0)],
   ['累计缓存token',number(cached),(prompt>0&&cached>0)?'缓存占比 '+(100*cached/prompt).toFixed(1)+'%':null],
   ['累计花费',cost({usd:s.cost_usd,cny:s.cost_cny})],
   ['平均首包耗时',seconds(s.avg_first_ms||0)],
   ['平均TTFT',seconds(s.avg_attempt_ms||0)],
   ['平均总耗时',seconds(s.avg_total_ms||0)],
   ['平均TPS',s.avg_tps==null?'-':Number(s.avg_tps).toFixed(2)]
  ]);

  renderPersonalModels(s.models,includeCanceled);
  updatePersonalPaginationUI(data);
  html('personalHistory',JSON.stringify([statusTimezone,layoutKey,data.history_columns,data.history]),()=>table(data.history||[],data.history_columns||[],false,false,'personalHistory'));
 }

 async function fetchPersonal(opts={}){
  if(!personalStatsEnabled||statusGateLocked||!personalQueries.length)return;
  if(personalController)personalController.abort();
  const req=new AbortController();
  personalController=req;
  if(!opts.silent)setPersonalMessage('正在查询个人调用统计…');
  try{
   const response=await fetch('/status/personal',{
    method:'POST',
    signal:req.signal,
    credentials:statusFetchCredentials(),
    cache:'no-store',
    headers:{'Content-Type':'application/json'},
    body:JSON.stringify({
     queries:personalQueries,
     range:personalRange,
     page:personalHistoryPage,
     limit:personalHistoryLimit
    })
   });
   let data=null;
   if(typeof response.text==='function'){
    const raw=await response.text();
    if(personalController!==req)return;
    try{
     data=raw?JSON.parse(raw):null;
    }catch(_){
     setPersonalMessage('查询接口返回非 JSON 响应（HTTP '+response.status+'），请检查反向代理是否放行 /status/personal','error');
     return;
    }
   }else{
    data=await response.json();
    if(personalController!==req)return;
   }
   if((response.status===401||response.status===403)&&data?.error?.code==='discord_auth_required'){
    enterRuntimeDiscordGate(data.error);
    return;
   }
   if(!response.ok){
    setPersonalMessage(data?.error?.message||('查询失败（HTTP '+response.status+'）'),'error');
    return;
   }
   lastPersonalFetch=Date.now();
   renderPersonalData(data);
  }catch(error){
   if(personalController===req&&error.name!=='AbortError'){
    setPersonalMessage(error.message||'个人数据查询失败','error');
   }
  }finally{
   if(personalController===req)personalController=null;
  }
 }

 function runPersonalQuery(list,persist=true){
  const err=validatePersonalQueries(list);
  if(err){
   setPersonalMessage(err,'error');
   return;
  }
  personalQueries=list.slice(0,10);
  personalHistoryPage=1;
  if(persist)savePersonalQueries(personalQueries);
  if($('personalClearBtn'))$('personalClearBtn').hidden=false;
  fetchPersonal();
 }

 function clearPersonalRefreshCooldown(){
  if(personalRefreshTimer){clearTimeout(personalRefreshTimer);personalRefreshTimer=null;}
  personalRefreshNextAt=0;
  const btn=$('personalRefreshBtn');
  if(btn){btn.disabled=false;btn.textContent='点击刷新';}
 }
 function syncPersonalRefreshButton(){
  const btn=$('personalRefreshBtn');
  const remain=personalRefreshNextAt-Date.now();
  if(remain>0){
   if(btn){btn.disabled=true;btn.textContent='点击刷新';}
   if(personalRefreshTimer)clearTimeout(personalRefreshTimer);
   personalRefreshTimer=setTimeout(syncPersonalRefreshButton,Math.min(1000,remain));
  }else{
   personalRefreshTimer=null;
   personalRefreshNextAt=0;
   if(btn){btn.disabled=false;btn.textContent='点击刷新';}
  }
 }
 function startPersonalRefreshCooldown(){
  personalRefreshNextAt=Date.now()+personalRefreshCooldownMs;
  syncPersonalRefreshButton();
 }

 function clearPersonalState(){
  if(personalController){personalController.abort();personalController=null;}
  clearPersonalRefreshCooldown();
  personalQueries=[];
  personalHistoryPage=1;
  personalHistoryTotal=0;
  lastPersonalFetch=0;
  savePersonalQueries([]);
  if($('personalQueryInput'))$('personalQueryInput').value='';
  if($('personalClearBtn'))$('personalClearBtn').hidden=false;
  if($('personalBadge'))$('personalBadge').hidden=true;
  if($('personalHeadActions'))$('personalHeadActions').hidden=false;
  if($('personalUpdated'))$('personalUpdated').textContent='';
  if($('personalTags')){$('personalTags').hidden=true;html('personalTags','empty','');}
  if($('personalEmpty'))$('personalEmpty').hidden=false;
  if($('personalBody')){$('personalBody').hidden=true;$('personalBody').className='personal-body hidden';}
  setPersonalMessage('');
  applyPersonalDisplayNames([]);
 }

 if($('personalRefreshBtn'))$('personalRefreshBtn').addEventListener('click',()=>{
  if(Date.now()<personalRefreshNextAt)return;
  if(!personalQueries.length){
   const typed=parsePersonalQueries($('personalQueryInput')?.value||'');
   if(typed.length){
    runPersonalQuery(typed,true);
    return;
   }
   setPersonalMessage('请先输入 Project ID 或昵称，或点击「读取本机配置」','warning');
   return;
  }
  startPersonalRefreshCooldown();
  fetchPersonal();
 });

 if($('personalQueryBtn'))$('personalQueryBtn').addEventListener('click',()=>{
  runPersonalQuery(parsePersonalQueries($('personalQueryInput')?.value||''),true);
 });
 if($('personalQueryInput'))$('personalQueryInput').addEventListener('keydown',e=>{
  if(e.key==='Enter'){
   e.preventDefault();
   runPersonalQuery(parsePersonalQueries($('personalQueryInput')?.value||''),true);
  }
 });
 if($('personalDraftBtn'))$('personalDraftBtn').addEventListener('click',()=>{
  const projects=readCredentialDraftProjects();
  if(!projects.length){
   setPersonalMessage('当前浏览器未检测到已保存的代理配置 Project ID，可先前往「生成代理配置」页面保存，或手动输入查询','warning');
   return;
  }
  if($('personalQueryInput'))$('personalQueryInput').value=projects.join(', ');
  runPersonalQuery(projects,false);
 });
 if($('personalClearBtn'))$('personalClearBtn').addEventListener('click',clearPersonalState);

 const rangeTabs=[['today','pRangeToday'],['yesterday','pRangeYesterday'],['7d','pRange7d'],['30d','pRange30d'],['all','pRangeAll']];
 for(const [idx,[rangeKey,btnId]] of rangeTabs.entries()){
  const btn=$(btnId);
  if(!btn)continue;
  btn.addEventListener('click',()=>{
   if(personalRange===rangeKey)return;
   setPersonalRangeUI(rangeKey);
   personalHistoryPage=1;
   if(personalQueries.length)fetchPersonal();
  });
  btn.addEventListener('keydown',e=>{
   let target=-1;
   if(e.key==='ArrowRight')target=(idx+1)%rangeTabs.length;
   else if(e.key==='ArrowLeft')target=(idx+rangeTabs.length-1)%rangeTabs.length;
   else if(e.key==='Home')target=0;
   else if(e.key==='End')target=rangeTabs.length-1;
   if(target>=0){
    e.preventDefault();
    const nextBtn=$(rangeTabs[target][1]);
    if(nextBtn&&typeof nextBtn.focus==='function')nextBtn.focus();
   }
  });
 }

 function triggerPersonalHistoryPage(newPage){
  personalHistoryPage=Math.max(1,newPage);
  if(personalQueries.length)fetchPersonal();
 }
 if($('personalHistoryLimit'))$('personalHistoryLimit').addEventListener('change',()=>{
  personalHistoryLimit=Math.max(1,Number($('personalHistoryLimit').value)||10);
  triggerPersonalHistoryPage(1);
 });
 if($('personalHistFirst'))$('personalHistFirst').addEventListener('click',()=>triggerPersonalHistoryPage(1));
 if($('personalHistPrev'))$('personalHistPrev').addEventListener('click',()=>triggerPersonalHistoryPage(personalHistoryPage-1));
 if($('personalHistNext'))$('personalHistNext').addEventListener('click',()=>triggerPersonalHistoryPage(personalHistoryPage+1));
 if($('personalHistLast'))$('personalHistLast').addEventListener('click',()=>triggerPersonalHistoryPage(Math.max(1,Math.ceil(personalHistoryTotal/personalHistoryLimit))));

 const draftProjects=readCredentialDraftProjects();
 if($('personalDraftBtn'))$('personalDraftBtn').hidden=false;
 if($('personalClearBtn'))$('personalClearBtn').hidden=false;
 if($('personalHeadActions'))$('personalHeadActions').hidden=false;
 const savedPersonal=readPersonalQueries();
 const initialPersonal=savedPersonal.length?savedPersonal:draftProjects.slice(0,10);
 if(initialPersonal.length){
  personalQueries=initialPersonal;
  if($('personalQueryInput'))$('personalQueryInput').value=initialPersonal.join(', ');
  if(!statusGateLocked)fetchPersonal({silent:true});
 }

 const resume=()=>{if(paused||statusGateLocked||!focused()){stop();return;}if(!timer&&!controller){lastFull=0;poll(generation);}};
 const focusChanged=()=>{if(pauseWhenUnfocused)resume();};
 stickyHeaders=createViewportTableHeaders();
 document.addEventListener('visibilitychange',focusChanged);window.addEventListener('blur',focusChanged);window.addEventListener('focus',focusChanged);window.addEventListener('pagehide',stop);window.addEventListener('pageshow',resume);if(!statusGateLocked)poll(generation);
})();
