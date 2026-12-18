// Appearance and announcement notice are supplied with this page; form data never leaves the browser.
let currentAppearanceSettings={};
(function(){
 const NOTICE_HIDE_KEY='gpp_credential_notice_hide';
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
 const source=document.getElementById('publicAppearance');
 if(!source)return;
 try{
  currentAppearanceSettings=JSON.parse(source.textContent);
  const appearance=currentAppearanceSettings;
  const style=document.documentElement&&document.documentElement.style;
  if(!(typeof matchesServerTheme==='function'&&matchesServerTheme(appearance.background_image))){
   if(style){
    if(appearance.font_size!==undefined)style.setProperty('--base-font-size',appearance.font_size);
    if(appearance.background_image!==undefined)style.setProperty('--bg-img',appearance.background_image);
   }
   if(typeof applyThemeColorFromBg==='function')applyThemeColorFromBg(appearance.background_image);
  }else if(appearance.font_color_type==='specified'&&appearance.font_color&&typeof applySpecifiedThemeColor==='function'){
   applySpecifiedThemeColor(appearance.font_color);
  }
  if(style)applyAppearanceSliders(style,appearance);
  if(appearance.status_page_enabled===false){
   const navStatus=document.getElementById('navStatusLink');
   if(navStatus)navStatus.hidden=true;
   if(typeof document.querySelectorAll==='function'){
    document.querySelectorAll('a[href="/status"]').forEach(el=>{el.hidden=true;});
   }
  }
 }catch(_){}

 const modal=document.getElementById('noticeModal');
 const body=document.getElementById('noticeModalBody');
 const openBtn=document.getElementById('openNoticeBtn');
 const closeBtn=document.getElementById('closeNoticeBtn');
 const closeTop=document.getElementById('closeNoticeTop');
 const dontShow=document.getElementById('noticeDontShowAgain');
 if(!modal||!body)return;

 const origin=(typeof window!=='undefined'&&window.location&&window.location.origin)||'';
 const buildFallbackNotice=base=>{
  const clean=String(base||'').replace(/\/+$/,'');
  const statusUrl=clean?clean+'/status':'/status';
  const credentialsUrl=clean?clean+'/credentials':'/credentials';
  return statusUrl+'\nGemini Platform Proxy 在线代理服务，支持多节点自动轮换、多 Key 轮询与流式抗截断。\n请求遇到 429 限流时将按服务端当前调度与重试策略自动重试，本服务不保存你的 Google API Key。\n请前往 '+credentialsUrl+' 生成客户端接入配置，并在 '+statusUrl+' 查看实时状态。';
 };
 const defaultNotice=typeof getDefaultPublicNotice==='function'
  ?getDefaultPublicNotice(origin)
  :buildFallbackNotice(origin);
 const rawNotice=typeof currentAppearanceSettings.credential_notice==='string'?currentAppearanceSettings.credential_notice.trim():'';
 body.textContent=rawNotice||defaultNotice;

 let dismissed=false;
 try{dismissed=window.localStorage.getItem(NOTICE_HIDE_KEY)==='1';}catch(_){}
 if(dontShow)dontShow.checked=dismissed;

 const syncDismissPref=()=>{
  if(!dontShow)return;
  try{
   if(dontShow.checked)window.localStorage.setItem(NOTICE_HIDE_KEY,'1');
   else window.localStorage.removeItem(NOTICE_HIDE_KEY);
  }catch(_){}
 };

 const showNotice=()=>{modal.classList?.remove('hidden');modal.className='notice-modal-backdrop';modal.hidden=false;modal.removeAttribute?.('hidden');};
 const hideNotice=()=>{syncDismissPref();modal.classList?.add('hidden');modal.className='notice-modal-backdrop hidden';modal.hidden=true;modal.setAttribute?.('hidden','');};

 // 未勾选「下次不再显示」时进入页面默认弹出公告；已勾选时保持初始 hidden 不动
 if(!dismissed)showNotice();
 else if(!modal.hidden){modal.classList?.add('hidden');modal.className='notice-modal-backdrop hidden';modal.hidden=true;modal.setAttribute?.('hidden','');}

 if(dontShow)dontShow.addEventListener('change',syncDismissPref);
 if(openBtn)openBtn.addEventListener('click',showNotice);
 if(closeBtn)closeBtn.addEventListener('click',hideNotice);
 if(closeTop)closeTop.addEventListener('click',hideNotice);
 modal.addEventListener('click',e=>{if(e.target===modal)hideNotice();});
 document.addEventListener('keydown',e=>{if(e.key==='Escape'&&!modal.hidden)hideNotice();});
})();
