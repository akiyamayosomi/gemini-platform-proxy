// Run with Node 22+, CHROME_PATH if needed, and optional --configured. Local fixtures only.
// Real Chromium geometry regression for page-scrolling table headers. Local fixtures only.
const fs=require('node:fs'),path=require('node:path'),http=require('node:http'),os=require('node:os');
const {spawn}=require('node:child_process'),assert=require('node:assert/strict');
const assets=path.join(__dirname,'../internal/infra/admin/assets');
const configured=process.argv.includes('--configured');
const out=process.env.ARENA_BROWSER_REPORT_DIR||path.join(os.tmpdir(),'arena-status-sticky-browser'+(configured?'-configured':''));fs.mkdirSync(out,{recursive:true});
const delay=ms=>new Promise(r=>setTimeout(r,ms));
let revision=0,empty=false,chrome,ws;const errors=[],results=[];
const cols=[['username','用户ID','text'],['model','模型','text'],['elapsed_ms','总时间','duration'],['current_wait_ms','当前排队时间','waiting'],['first_ms','总首字','duration'],['attempt_ms','首字','duration'],['total_429','累计429次数','number'],['tried_nodes','已尝试节点数','number'],['prompt_tokens','输入Token','number'],['cached_tokens','缓存Token','number'],['output_tokens','输出Token','number'],['tps','TPS','tps'],['node_name','节点','text'],['error_reason','结束原因','text']].map(([id,label,kind])=>({id,label,kind}));
const rows=()=>Array.from({length:30},(_,i)=>({username:'demo-user-'+revision+'-'+i,model:'gemini-demo-model',elapsed_ms:12345,current_wait_ms:10000,first_ms:6000,attempt_ms:1000,total_429:5,tried_nodes:2,prompt_tokens:10000,cached_tokens:1000,output_tokens:6000,tps:30,node_name:'test-node',error_reason:'用于表头对齐的本地测试文本'}));
const server=http.createServer((req,res)=>{
 const route=req.url.split('?')[0];let body,type='application/json';
 if(route==='/status/data')body=JSON.stringify({updated_at:Date.now(),history_available:true,policy:{version:'v1.0.0-fixture',enabled:true},active_columns:cols,history_columns:cols,active:empty?[]:rows(),history:rows(),active_count:30,run:{requests:30},table_layout:configured?{cell_padding:9,header_font_size:15,header_height:47,active_widths:{username:220,model:300,elapsed_ms:170,error_reason:380},history_widths:{username:220,model:300,elapsed_ms:170,error_reason:380}}:{}});
 else if(route==='/status/personal')body=JSON.stringify({found:true,merged_count:1,display_names:['demo-user'],history_columns:cols,history:rows(),summary:{models:Array.from({length:30},(_,i)=>({model:'demo-model-'+i,requests:10,success:9,prompt_tokens:500,output_tokens:300}))}});
 else if(route==='/status.css'){type='text/css';body=['base.css','components.css','public-status.css'].map(x=>fs.readFileSync(path.join(assets,x),'utf8')).join('\n');}
 else{const files={'/status':'public-status.html','/status.js':'public-status.js','/status-theme.js':'appearance-theme.js'};if(!files[route]){res.writeHead(404).end();return;}type=route==='/status'?'text/html':'text/javascript';body=fs.readFileSync(path.join(assets,files[route]),'utf8').replaceAll('{{PUBLIC_BACKGROUND_CSS}}','none');}
 res.writeHead(200,{'Content-Type':type+';charset=utf-8','Cache-Control':'no-store'});res.end(body);
});
async function main(){
 await new Promise(r=>server.listen(0,'127.0.0.1',r));
 console.log('Local fixture server ready');
 const profile=fs.mkdtempSync(path.join(os.tmpdir(),'arena-sticky-'));
 chrome=spawn(process.env.CHROME_PATH||'C:/Program Files/Google/Chrome/Application/chrome.exe',['--headless=new','--disable-gpu','--disable-software-rasterizer','--disable-gpu-shader-disk-cache','--disable-background-networking','--disable-background-timer-throttling','--disable-renderer-backgrounding','--disable-extensions','--no-first-run','--remote-debugging-port=0','--user-data-dir='+profile,'about:blank'],{windowsHide:true,stdio:['ignore','ignore','pipe']});
 chrome.stderr.on('data',b=>{if(/fatal|error|devtools/i.test(b.toString()))console.error(b.toString().slice(0,500));});
 chrome.on('exit',(code)=>console.log('Chromium exit',code));
 const portFile=path.join(profile,'DevToolsActivePort');for(let i=0;i<100&&!fs.existsSync(portFile);i++)await delay(100);
 const port=fs.readFileSync(portFile,'utf8').split(/\r?\n/)[0];
 const target=(await(await fetch('http://127.0.0.1:'+port+'/json/list')).json()).find(x=>x.type==='page');
 ws=new WebSocket(target.webSocketDebuggerUrl);await new Promise((r,j)=>{ws.onopen=r;ws.onerror=j;});
 console.log('Chromium debugger connected');
 let next=0;const pending=new Map();ws.onmessage=e=>{const m=JSON.parse(e.data);if(pending.has(m.id)){const [r,j]=pending.get(m.id);pending.delete(m.id);m.error?j(m.error):r(m.result);}if(m.method==='Runtime.exceptionThrown')errors.push(m.params.exceptionDetails.text+': '+(m.params.exceptionDetails.exception?.description||''));};
 const send=(method,params={})=>new Promise((r,j)=>{const id=++next;const timeout=setTimeout(()=>{pending.delete(id);j(Error('CDP timed out: '+method));},12000);pending.set(id,[v=>{clearTimeout(timeout);r(v);},e=>{clearTimeout(timeout);j(e);}]);ws.send(JSON.stringify({id,method,params}));});
 const evaluate=async expression=>{const v=await send('Runtime.evaluate',{expression,returnByValue:true,awaitPromise:true});if(v.exceptionDetails)throw Error(v.exceptionDetails.exception?.description||v.exceptionDetails.text);return v.result.value;};
 const settle=()=>evaluate('new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(()=>requestAnimationFrame(r))))');
 await send('Runtime.enable');await send('Page.enable');
 await send('Page.addScriptToEvaluateOnNewDocument',{source:`localStorage.setItem('gpp_status_personal','["demo-user"]');`});
 await send('Page.navigate',{url:'http://127.0.0.1:'+server.address().port+'/status'});
 console.log('Page navigated');
 for(let i=0;i<100;i++){if(await evaluate(`['active','history','personalModels','personalHistory'].every(id=>document.querySelector('#'+id+' tbody tr'))`))break;await delay(100);}
 assert.equal(await evaluate(`['active','history','personalModels','personalHistory'].every(id=>document.querySelector('#'+id+' tbody tr'))`),true);
 await evaluate(`document.getElementById('pause').click();document.documentElement.style.scrollBehavior='auto';const tail=document.createElement('div');tail.style.height='120vh';document.body.appendChild(tail);`);
 const textGeometry=id=>evaluate(`(()=>{const w=document.getElementById('${id}'),o=document.querySelector('.arena-floating-header');const a=[...w.querySelectorAll('thead th')],b=[...o.querySelectorAll('th')];const metric=c=>{const label=c.querySelector('.cell-label')||c,r=document.createRange();r.selectNodeContents(label);const box=r.getBoundingClientRect(),style=getComputedStyle(c);return {text:c.textContent,font:style.fontSize,padding:style.padding,cellWidth:c.getBoundingClientRect().width,cellHeight:c.getBoundingClientRect().height,labelWidth:label.getBoundingClientRect().width,textWidth:box.width,textHeight:box.height};};return a.map((c,i)=>({source:metric(c),floating:metric(b[i])}));})()`);
 const measure=id=>evaluate(`(()=>{const w=document.getElementById('${id}'),t=w.querySelector('table'),o=document.querySelector('.arena-floating-header');const r=t.getBoundingClientRect(),h=t.tHead.getBoundingClientRect(),or=o.getBoundingClientRect();const a=Array.from(t.tHead.rows[0].cells),b=Array.from(o.querySelectorAll('th'));return {visible:!o.hidden,headerTop:h.top,tableBottom:r.bottom,overlayTop:or.top,overlayBottom:or.bottom,overlayWidth:or.width,expanded:w.scrollHeight<=w.clientHeight+1,alignment:a.length===b.length?Math.max(...a.map((c,i)=>Math.abs(c.getBoundingClientRect().left-b[i].getBoundingClientRect().left)),...a.map((c,i)=>Math.abs(c.getBoundingClientRect().width-b[i].getBoundingClientRect().width))):999};})()`);
 for(const width of [1280,800,650,390,360,1280]){
  console.log('Checking viewport',width);
  await send('Emulation.setDeviceMetricsOverride',{width,height:844,deviceScaleFactor:1,mobile:width<500});await settle();
  for(const id of ['active','personalModels','personalHistory','history']){
   await evaluate(`window.scrollTo(0,document.querySelector('#${id} table').getBoundingClientRect().top+scrollY-100)`);await settle();
   assert.equal((await measure(id)).visible,false,id+' header must remain natural before crossing viewport');
   await evaluate(`window.scrollTo(0,document.querySelector('#${id} table').getBoundingClientRect().top+scrollY+200)`);await settle();
   let m=await measure(id);assert.ok(m.visible&&m.expanded&&Math.abs(m.overlayTop)<1&&m.alignment<1.1,JSON.stringify({width,id,stage:'sticky',m}));
   await evaluate(`document.getElementById('${id}').scrollLeft=160`);await settle();m=await measure(id);assert.ok(m.alignment<1.1,JSON.stringify({width,id,stage:'horizontal',m}));
   const text=await textGeometry(id);results.push({width,id,...m,text});for(const entry of text){assert.ok(Math.abs(entry.source.textHeight-entry.floating.textHeight)<0.6&&entry.source.font===entry.floating.font&&entry.source.padding===entry.floating.padding,JSON.stringify({width,id,issue:'typography',entry}));if(entry.source.textWidth<=entry.source.labelWidth+0.1)assert.ok(entry.floating.textWidth<=entry.floating.labelWidth+0.1,JSON.stringify({width,id,issue:'new ellipsis',entry}));}
   if(id==='active'){const shot=await send('Page.captureScreenshot',{format:'png'});fs.writeFileSync(path.join(out,'sticky-'+width+'.png'),Buffer.from(shot.data,'base64'));}
   await evaluate(`window.scrollTo(0,document.querySelector('#${id} table').getBoundingClientRect().bottom+scrollY-12)`);await settle();m=await measure(id);assert.ok(m.visible&&m.overlayTop<0&&Math.abs(m.overlayBottom-m.tableBottom)<1.1,JSON.stringify({width,id,stage:'bottom',m}));
   await evaluate(`window.scrollBy(0,30)`);await settle();assert.equal((await measure(id)).visible,false,id+' header must leave with table');
   await evaluate(`document.getElementById('${id}').scrollLeft=0`);
  }
 }
 // Live DOM replacement and empty-data transitions while the header is stuck.
 await evaluate(`window.scrollTo(0,document.querySelector('#active table').getBoundingClientRect().top+scrollY+200)`);await settle();revision++;
 await evaluate(`document.getElementById('pause').click()`);
 for(let i=0;i<100;i++){if(await evaluate(`document.querySelector('#active tbody').textContent.includes('demo-user-1-')`))break;await delay(50);}
 await evaluate(`document.getElementById('pause').click()`);await settle();assert.ok((await measure('active')).alignment<1.1);
 empty=true;await evaluate(`document.getElementById('pause').click()`);
 for(let i=0;i<100;i++){if(await evaluate(`!document.querySelector('#active table')`))break;await delay(50);}
 await settle();assert.equal(await evaluate(`document.querySelector('.arena-floating-header').hidden`),true);
 assert.deepEqual(errors,[]);fs.writeFileSync(path.join(out,'browser-report.json'),JSON.stringify({passed:true,errors,results},null,2));console.log('PASS: five desktop/mobile widths, four expanded tables, matching header typography, no new ellipsis, horizontal alignment, bottom containment and live refresh.');
}
const guard=setTimeout(()=>{console.error('Browser test timed out');chrome?.kill();process.exit(1);},90000);
main().catch(e=>{console.error(e);process.exitCode=1;}).finally(()=>{clearTimeout(guard);ws?.close();chrome?.kill();server.close();});
