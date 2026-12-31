const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const settle=async()=>{for(let i=0;i<6;i++)await new Promise(setImmediate);};

test('public policy displays the complete region rotation list and supports legacy single-region data',async()=>{
 const h=harness();await settle();await settle();
 h.setData({policy:{location:'us',locations:['us','global','europe-west1']}});await h.tick(5);
 assert.ok(h.get('policy').innerHTML.includes('us, global, europe-west1'));
 assert.ok(!h.get('policy').innerHTML.includes('→'));
 assert.ok(!h.get('policy').innerHTML.includes('Carbon 排队超时'));
 assert.ok(!h.get('policy').innerHTML.includes('undefined'));
 h.setData({policy:{location:'global'}});await h.tick(5);
 assert.ok(h.get('policy').innerHTML.includes('global'));assert.ok(!h.get('policy').innerHTML.includes('europe-west1'));
});
function harness(){
 const elements=new Map(),listeners={},timers=new Map();let next=0,calls=0,inflight=0,max=0,clock=10000,focused=true;const urls=[],windowEvents={};class ClockDate extends Date{constructor(...args){super(...(args.length?args:[clock]));}static now(){return clock;}}
 const get=id=>{if(!elements.has(id))elements.set(id,{value:id==='interval'?'1000':'',textContent:'',className:'',writes:0,attrs:{},events:{},addEventListener(name,fn){this.events[name]=fn;},setAttribute(k,v){this.attrs[k]=v;},scrollIntoView(opts){this.scrolledWith=opts;},set innerHTML(v){this.html=v;this.writes++;},get innerHTML(){return this.html||'';}});return elements.get(id);};
 let data={refresh:{pause_when_unfocused:true},updated_at:Date.now(),history_available:true,run:{since:1,requests:2,success:1,errors:1,canceled:1,tokens:3},policy:{version:"v1.0.0-test",enabled:true,retry_interval_seconds:3,switch_after_429:8},available_nodes:10,active_count:1,active_columns:[{id:'model',label:'模型',kind:'text'}],history_columns:[{id:'result',label:'结果',kind:'text'}],active:[{model:'<img src=x onerror=evil>',elapsed_ms:1000}],history:[{result:'成功'}]};
 const document={hasFocus:()=>focused,hidden:false,getElementById:get,querySelectorAll:()=>[],addEventListener:(name,fn)=>listeners[name]=fn};
 const ctx=vm.createContext({document,window:{addEventListener:(name,fn)=>windowEvents[name]=fn},Date:ClockDate,AbortController,setTimeout(fn,delay){assert.ok([120,600,1000].includes(delay));timers.set(++next,{fn,at:clock+delay});return next;},clearTimeout:id=>timers.delete(id),fetch:async(url,options)=>{assert.ok(['/status/data','/status/data?part=active'].includes(url));urls.push(url);assert.equal(options.credentials,'omit');calls++;inflight++;max=Math.max(max,inflight);await settle();inflight--;return {ok:true,json:async()=>url.includes('?part=active')?{active:data.active,active_columns:data.active_columns,updated_at:data.updated_at,winners:data.winners}:data};}});
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.js'),'utf8'),ctx);
 return {get,document,timers,urls,resize:()=>windowEvents.resize(),blur:()=>{focused=false;windowEvents.blur();},focus:()=>{focused=true;windowEvents.focus();},visibility:()=>listeners.visibilitychange(),setData:v=>data={...data,...v},calls:()=>calls,max:()=>max,tick:async(n=1)=>{for(let i=0;i<n;i++){const [id,item]=[...timers].sort((a,b)=>a[1].at-b[1].at)[0];timers.delete(id);clock=item.at;item.fn();await settle();await settle();}}};
}
test('anonymous status renders only selected columns, escapes text and shares one poll loop',async()=>{
 const h=harness();await settle();await settle();assert.ok(h.get('active').innerHTML.includes('&lt;img'));assert.ok(!h.get('active').innerHTML.includes('<img'));assert.ok(!h.get('active').innerHTML.includes('总时间'));
 const writes=h.get('history').writes;await h.tick();assert.equal(h.get('history').writes,writes);assert.equal(h.max(),1);
 h.setData({active_columns:[],history_columns:[],active:[],history:[]});await h.tick(5);assert.ok(h.get('active').innerHTML.includes('未启用显示字段'));assert.ok(h.get('history').innerHTML.includes('未启用显示字段'));
 h.get('pause').events.click();assert.equal(h.timers.size,0);h.get('pause').events.click();await settle();await settle();assert.equal(h.timers.size,1);
 h.document.hidden=true;h.visibility();assert.equal(h.timers.size,0);
});
test('lobby notice updates on full refresh, escapes markup and hides when cleared',async()=>{
 const h=harness();await settle();await settle();
 assert.equal(h.get('lobbyNotice').hidden,true);
 h.setData({lobby_notice:'<b>公告</b>\r\n  \r\nhttps://example.test/status'});
 await h.tick(5);
 assert.equal(h.get('lobbyNotice').hidden,false);
 assert.match(h.get('lobbyNoticeBody').innerHTML,/&lt;b&gt;/);
 assert.match(h.get('lobbyNoticeBody').innerHTML,/&lt;\/b&gt;\n<a /);
 assert.match(h.get('lobbyNoticeBody').innerHTML,/<a href="https:\/\/example\.test\/status">/);
 h.setData({lobby_notice:''});
 await h.tick(5);
 assert.equal(h.get('lobbyNotice').hidden,true);
});
test('administrator can choose public active/history fields with Column Studio',async()=>{
 const makeBox=()=>({innerHTML:'',value:'',checked:false,dataset:{},classList:{toggle(){},add(){},remove(){}},addEventListener(){},querySelectorAll:()=>[]});
 const pageRoot=makeBox(),activeList=makeBox(),libList=makeBox(),previewStrip=makeBox();
 const inputs={'#page-public':pageRoot,'#colStudioActiveList':activeList,'#colStudioLibraryList':libList,'#colStudioPreviewStrip':previewStrip};
 let saved;
 const ctx=vm.createContext({$:id=>{if(!inputs[id])inputs[id]=makeBox();return inputs[id];},esc:String,toast(){},window:{location:{origin:'https://example.test'},addEventListener(){}},URL,API:{settings:{get:async()=>({settings:{public_service:{enabled:true},public_active_fields:['model','elapsed_ms'],public_history_fields:[]}}),put:async value=>saved=value}}});
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/page-public.js'),'utf8'),ctx);await ctx.loadPublicService();
 assert.ok(pageRoot.innerHTML.includes('在途请求表列配置'));
 assert.ok(activeList.innerHTML.includes('data-col-id="model"'));
 assert.ok(activeList.innerHTML.includes('data-col-id="elapsed_ms"'));
 assert.ok(!activeList.innerHTML.includes('data-col-id="username"'));
 assert.ok(libList.innerHTML.includes('username'));
 assert.ok(libList.innerHTML.includes('cost'));
 ctx.switchColStudioTarget('history');
 assert.ok(libList.innerHTML.includes('error_reason'));
 await ctx.savePublicService();assert.deepEqual(Array.from(saved.public_active_fields),['model','elapsed_ms']);assert.deepEqual(Array.from(saved.public_history_fields),[]);
});

test('optional currency and nullable fields render accurately and safely',async()=>{
 const h=harness();await settle();await settle();
 h.setData({history_columns:[{id:'cost',label:'花费',kind:'cost'},{id:'success',label:'success',kind:'boolean'},{id:'error_reason',label:'error',kind:'text'}],history:[{cost:{usd:0.001,cny:null},success:null,error_reason:'<script>bad</script>'}]});
 await h.tick(5);const html=h.get('history').innerHTML;
 assert.ok(html.includes('$0.00'));assert.ok(!html.includes('¥0.00'));assert.ok(!html.includes('<script>'));assert.ok(html.includes('&lt;script&gt;'));
});

test('every backend field has a matching administrative checkbox',()=>{
 const backend=fs.readFileSync(path.join(__dirname,'../internal/infra/config/public_status.go'),'utf8');
 const catalogs=[...backend.matchAll(/return \[\]PublicField\{((?:\{[^{}]*\}|\s|,)*)\}/g)].map(m=>[...m[1].matchAll(/\{"([^"]+)",/g)].map(v=>v[1]));
 assert.equal(catalogs.length,2);
 const ctx=vm.createContext({document:{addEventListener(){}},window:{addEventListener(){}}});vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/page-public.js'),'utf8'),ctx);
 for(const [i,k] of ['public_active_fields','public_history_fields'].entries()){
 const choices=vm.runInContext(`PUBLIC_STATUS_FIELDS.find(f=>f.k==='${k}').choices.map(c=>c[0])`,ctx);
 assert.deepEqual(Array.from(choices),catalogs[i]);assert.equal(new Set(choices).size,choices.length);
 }
});

test('public and management pages load the same palette algorithm and components',()=>{
 const asset=name=>fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/',name),'utf8');
 assert.ok(asset('admin.html').includes('appearance-theme.js'));
 assert.ok(asset('public-status.html').includes('/status-theme.js'));
 assert.ok(!asset('page-appearance-ui.js').includes('function applyThemeColorFromBg'));
 const style={};const ctx=vm.createContext({currentAppearanceSettings:{font_color_type:'specified',font_color:'#abc123'},document:{documentElement:{style:{setProperty:(k,v)=>style[k]=v}}}});
 vm.runInContext(asset('appearance-theme.js'),ctx);
 ctx.extractAndSetColors({getImageData:()=>({data:new Uint8ClampedArray([0,47,167,255])})});
 assert.equal(style['--text-custom'],'#f6f1e9','specified theme color must keep high-contrast readable text on dark bg');
 assert.equal(style['--gold'],'#abc123','specified theme color derives --gold via HSL palette');
 assert.ok(style['--glass-solid']);
 assert.ok(style['--card-rgb']);

 // Bright background still yields dark readable text #2c1d08 even in specified theme mode
 ctx.applyPaletteFromRGB(59,130,246,245,245,245);
 assert.equal(style['--text-custom'],'#2c1d08');
});

test('one active poll per second, full refresh per five seconds, real pause and cosmetic refresh',async()=>{
 const h=harness();await settle();await settle();await h.tick(5);
 assert.deepEqual(h.urls,['/status/data',...Array(4).fill('/status/data?part=active'),'/status/data']);
 const before=h.calls();h.get('refresh').events.click();await settle();assert.equal(h.calls(),before);assert.equal(h.get('refresh').textContent,'已刷新');
 await h.tick();assert.equal(h.calls(),before);
 h.blur();await settle();assert.equal(h.timers.size,0);h.focus();await settle();await settle();assert.equal(h.timers.size,1);
 h.get('pause').events.click();assert.equal(h.timers.size,0);h.blur();h.focus();await settle();assert.equal(h.timers.size,0);
 h.get('pause').events.click();await settle();await settle();assert.equal(h.timers.size,1);
});
test('summary includes canceled requests in success rate, server weighted TPS and two-decimal dual costs',async()=>{
 const h=harness();await settle();await settle();h.setData({run:{requests:10,success:6,errors:4,canceled:2,prompt_tokens:100,output_tokens:200,cached_tokens:20,cost_usd:1.234,cost_cny:8.891,avg_total_ms:5000,avg_first_ms:1000,avg_attempt_ms:500,avg_tps:50}});await h.tick(5);
 const html=h.get('run').innerHTML;for(const value of ['60.00%','成功率','<small class="metric-note">其中取消 2 条</small>','$1.23 / ¥8.89','50.00','0.50s'])assert.ok(html.includes(value));
});

test('field controls persist configured order and can move a selected row',async()=>{
 const makeBox=()=>({innerHTML:'',value:'',checked:false,dataset:{},classList:{toggle(){},add(){},remove(){}},addEventListener(){},querySelectorAll:()=>[]});
 const activeList=makeBox(),inputs={'#colStudioActiveList':activeList};let saved;
 const ctx=vm.createContext({$:id=>{if(!inputs[id])inputs[id]=makeBox();return inputs[id];},esc:String,toast(){},window:{location:{origin:'https://example.test'},addEventListener(){}},URL,API:{settings:{get:async()=>({settings:{public_service:{enabled:true},public_history_fields:['node_name','model'],public_active_fields:[]}}),put:async v=>saved=v}}});
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/page-public.js'),'utf8'),ctx);await ctx.loadPublicService();
 ctx.switchColStudioTarget('history');
 assert.ok(activeList.innerHTML.indexOf('data-col-id="node_name"')<activeList.innerHTML.indexOf('data-col-id="model"'));
 ctx.colStudioStepField('model',-1);await ctx.savePublicService();assert.deepEqual(Array.from(saved.public_history_fields),['model','node_name']);
});

test('credential packet has prominent warnings on both sides',()=>{
 const html=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/credential-builder.html'),'utf8'),field=html.indexOf('<textarea id="password"');
 assert.ok(html.indexOf('↓↓↓这个内容绝对不能泄露给其它人↓↓↓')<field);assert.ok(html.indexOf('↑↑↑这个内容绝对不能泄露给其它人↑↑↑')>field);
});
test('current attempt waits display zero and clear after first data',async()=>{
 const h=harness();await settle();await settle();h.setData({active_columns:[{id:'current_wait_ms',label:'排队时间',kind:'waiting'}],active:[{current_wait_ms:0}]});await h.tick();assert.ok(h.get('active').innerHTML.includes('0.00s'));
 // Changing null/non-null must update the cell even without rebuilding the table.
 const css=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.css'),'utf8');assert.ok(css.includes('#active{height:auto;max-height:none;'));
});

test('thinking fallback explanation appears below the thinking level',async()=>{
 const h=harness();await settle();await settle();const html=h.get('policy').innerHTML;assert.ok(html.includes('v1.0.0-test'));assert.ok(html.indexOf('大厅状态')<html.indexOf('版本'));assert.ok(html.indexOf('版本')<html.indexOf('location'));assert.ok(html.includes('思考等级'));assert.ok(html.includes('<small'));assert.ok(html.includes('仅在请求本身未自带思考等级时进行指定。'));
});

test('table keeps identifiers readable, columns compact and waits in truncated seconds',async()=>{
 const h=harness();await settle();await settle();h.setData({active_columns:[{id:'username',label:'用户ID',kind:'text'},{id:'model',label:'模型',kind:'text'},{id:'current_wait_ms',label:'排队时间',kind:'waiting'}],active:[{username:'example-project-a',model:'gemini-4-argon',current_wait_ms:12349}]});await h.tick();
 const html=h.get('active').innerHTML;assert.ok(html.includes('col-id'));assert.ok(html.includes('col-model'));assert.ok(html.includes('12.34s'));assert.ok(!html.includes('12.35s'));assert.ok(!html.includes('12349'));
 const css=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.css'),'utf8');assert.ok(css.includes('table-layout:auto'));assert.ok(css.includes('.cell-ellipsis-3'));assert.ok(!css.includes('table-layout:fixed'));
});

test('default tables restore natural layout without forced widths, heights or clipping',async()=>{
 const h=harness();await settle();await settle();const initial=h.get('active').innerHTML;
 assert.ok(initial.includes('natural-table'));assert.ok(!initial.includes('stable-table'));assert.ok(!initial.includes('<colgroup>'));assert.ok(!initial.includes('style="width:'));
 h.setData({active:[{model:'gemini-model-with-long-name-that-must-remain-visible'}]});await h.tick();assert.ok(h.get('active').innerHTML.includes('gemini-model-with-long-name-that-must-remain-visible'));
 const css=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.css'),'utf8');assert.ok(!css.includes('height:60px'));assert.ok(!css.includes('height:38px'));assert.ok(css.includes('.cell-ellipsis-3'));
});

test('winner box supports multiple users, escapes content, expires and does not replay celebrations',async()=>{
 const h=harness();await settle();await settle();
 h.setData({updated_at:11000,winners:[{id:'one',username:'<img onerror=bad>',model:'gemini-test',first_ms:12345,won_at:11000,expires_at:71000},{id:'two',username:'friend',model:'gemini-other',first_ms:900,won_at:11000,expires_at:71000}]});
 await h.tick();let html=h.get('winners').innerHTML;assert.ok(html.includes('&lt;img'));assert.ok(!html.includes('<img'));assert.ok(html.includes('friend'));assert.ok(html.includes('12.34s'));assert.equal((html.match(/<i style=/g)||[]).length,12);
 const writes=h.get('winners').writes;h.setData({updated_at:12000});await h.tick();assert.equal(h.get('winners').writes,writes);
 h.setData({updated_at:72000,winners:[]});await h.tick();assert.ok(h.get('winners').innerHTML.includes('近期暂无最快响应记录'));assert.ok(!h.get('winners').innerHTML.includes('friend'));
 const css=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.css'),'utf8');assert.ok(css.includes('prefers-reduced-motion'));assert.ok(css.includes('900ms'));assert.ok(!fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.js'),'utf8').includes('Audio'));
});
test('layout settings independently control active and history widths and refresh without changed values',async()=>{
 const h=harness();await settle();await settle();
 h.setData({table_layout:{active_widths:{model:220},history_widths:{result:130}},history_columns:[{id:'result',label:'结果',kind:'text'}]});await h.tick(5);
 assert.ok(h.get('active').innerHTML.includes('width:194px'));assert.ok(h.get('history').innerHTML.includes('width:104px'));
 h.setData({table_layout:{active_widths:{model:180},history_widths:{result:140}}});await h.tick(5);assert.ok(h.get('active').innerHTML.includes('width:154px'));assert.ok(h.get('history').innerHTML.includes('width:114px'));
 const makeBox=()=>({innerHTML:'',value:'',checked:false,dataset:{},classList:{toggle(){},add(){},remove(){}},addEventListener(){},querySelectorAll:()=>[]});
 const inputs={'#colStudioActiveList':makeBox(),'#pubLayoutRowHeight':Object.assign(makeBox(),{value:'70'})};
 const ctx=vm.createContext({$:id=>inputs[id]||null,esc:String});
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/page-public.js'),'utf8'),ctx);
 ctx.hydrateColStudioState({public_active_fields:['model'],public_table_layout:{active_widths:{model:220},row_height:70}});
 ctx.renderColStudioEnabledList();
 assert.ok(inputs['#colStudioActiveList'].innerHTML.includes('value="220"'));
 const value=ctx.buildPublicTableLayoutPayload();assert.equal(value.active_widths.model,220);assert.equal(value.row_height,70);
 inputs['#pubLayoutRowHeight'].value='bad';
 assert.throws(()=>ctx.buildPublicTableLayoutPayload());
});


test('unfocused refresh defaults can be disabled without bypassing manual pause',async()=>{
 const h=harness();await settle();await settle();h.setData({refresh:{pause_when_unfocused:false}});await h.tick(5);
 const before=h.calls();h.blur();assert.equal(h.timers.size,1);h.document.hidden=true;h.visibility();assert.equal(h.timers.size,1);await h.tick();assert.equal(h.calls(),before+1);
 h.get('pause').events.click();assert.equal(h.timers.size,0);h.focus();h.visibility();assert.equal(h.timers.size,0);
 h.get('pause').events.click();await settle();await settle();assert.equal(h.timers.size,1);
 h.setData({refresh:{pause_when_unfocused:true}});await h.tick(5);assert.equal(h.timers.size,0);
 h.document.hidden=false;h.focus();await settle();await settle();assert.equal(h.timers.size,1);
});

test('status badges render all 10 upstream statuses with exact colors including pvp-gray and brewing pvp-blue',async()=>{
 const h=harness();await settle();await settle();
 const labels=[
  '准备请求 (･ω･)ﾉ',
  'PVP中 (ง •̀_•́)ง',
  '酝酿中 (･ω･?)',
  '输出中 (ﾉ>ω<)ﾉ',
  'P输了 (´;ω;`)',
  '出错了 (; ´Д｀)',
  '成功结束 (๑•̀ㅂ•́)و',
  '出字取消 Σ(ﾟДﾟ)!!',
  '请求取消 (´-ω-`)',
  '失败收场 (つд⊂)',
 ];
 h.setData({active_columns:[{id:'raw_status',label:'处理状态',kind:'text'},{id:'state',label:'状态',kind:'text'}],active:labels.map(label=>({raw_status:label,state:label}))});await h.tick();
 const html=h.get('active').innerHTML;
 assert.equal((html.match(/pvp-gray/g)||[]).length,6);
 assert.equal((html.match(/pvp-yellow/g)||[]).length,2);
 assert.equal((html.match(/pvp-blue/g)||[]).length,4);
 assert.equal((html.match(/pvp-green/g)||[]).length,2);
 assert.equal((html.match(/pvp-red/g)||[]).length,6);
 assert.ok(html.includes('class="pvp-state pvp-gray">准备请求 (･ω･)ﾉ</span>'));
 assert.ok(html.includes('class="pvp-state pvp-blue">酝酿中 (･ω･?)</span>'));
 assert.ok(html.includes('class="pvp-state pvp-blue">输出中 (ﾉ&gt;ω&lt;)ﾉ</span>'));
 assert.ok(html.includes('class="pvp-state pvp-gray">出字取消 Σ(ﾟДﾟ)!!</span>'));
 assert.ok(html.includes('class="pvp-state pvp-gray">请求取消 (´-ω-`)</span>'));
 const css=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.css'),'utf8');
 assert.ok(css.includes('.pvp-state.pvp-gray'));
 assert.ok(css.includes('.finish-muted'));
});

test('finish reasons retain tooltips and use colors in both request tables',async()=>{
 const h=harness();await settle();await settle();
 const columns=[{id:'finish_reason',label:'结束原因',kind:'finish'}];
 const rows=['正常完成','出字取消','审查截断','版权拦截','其它原因结束','用户取消','响应格式错误','HTTP 502','HTTP 200','上游取消','客户端断连','意外中断','版本更新'].map(label=>({finish_reason:{label,detail:'<detail>'}}));
 h.setData({active_columns:columns,history_columns:columns,active:rows,history:rows});await h.tick(5);
 for(const id of ['active','history']){
  const html=h.get(id).innerHTML;
  assert.equal((html.match(/finish-success/g)||[]).length,1);
  assert.equal((html.match(/finish-warning/g)||[]).length,3);
  assert.equal((html.match(/finish-muted/g)||[]).length,2);
  assert.equal((html.match(/finish-error/g)||[]).length,7);
  assert.ok(html.includes('class="finish-muted" title="&lt;detail&gt;">出字取消</span>'));
  assert.ok(html.includes('class="finish-muted" title="&lt;detail&gt;">用户取消</span>'));
  assert.ok(html.includes('class="finish-error" title="&lt;detail&gt;">HTTP 200</span>'));
  assert.ok(html.includes('title="&lt;detail&gt;"'));
 }
 const page=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.html'),'utf8');
 assert.ok(page.lastIndexOf('</section>',page.indexOf('</main>'))>page.indexOf('id="history"'));
 assert.doesNotMatch(page.slice(page.indexOf('id="history"'),page.indexOf('</main>')),/<section/);
});

test('outputting winners have no expiry, finish starts retention and does not replay confetti',async()=>{
 const h=harness();await settle();await settle();
 const winner={id:'long',username:'long-output',model:'gemini-test',first_ms:1234,won_at:11000,finished_at:0,expires_at:0};
 h.setData({updated_at:11000,winners:[winner]});await h.tick();assert.ok(h.get('winners').innerHTML.includes('long-output'));
 h.setData({updated_at:131000});await h.tick();assert.ok(h.get('winners').innerHTML.includes('long-output'));
 h.setData({updated_at:132000,winners:[{...winner,finished_at:132000,expires_at:192000}]});await h.tick();assert.ok(h.get('winners').innerHTML.includes('long-output'));assert.ok(!h.get('winners').innerHTML.includes('winner-confetti'));
 h.setData({updated_at:192000});await h.tick();assert.ok(!h.get('winners').innerHTML.includes('long-output'));
});
test('record numbers omit grouping in active and history without changing other numbers',async()=>{
 const h=harness();await settle();await settle();
 const columns=[{id:'record_id',kind:'number',label:'记录编号'},{id:'output_tokens',kind:'number',label:'输出Token'}];
 h.setData({active_columns:columns,history_columns:columns,active:[{record_id:1234567,output_tokens:1234567}],history:[{record_id:7654321,output_tokens:1234567}]});await h.tick(5);
 const active=h.get('active').innerHTML,history=h.get('history').innerHTML;assert.ok(active.includes('1234567'));assert.ok(history.includes('7654321'));assert.ok(!history.includes('7,654,321'));
 assert.ok(active.includes('1,234,567'));assert.ok(history.includes('1,234,567'));
});

test('weighted TPS is consumed from matching server samples rather than cumulative tokens over averages',async()=>{
 const h=harness();await settle();await settle();h.setData({run:{requests:5,success:2,errors:3,canceled:1,output_tokens:999999,avg_total_ms:4000,avg_first_ms:1000,avg_tps:18.181818,tps_samples:2}});await h.tick(5);
 assert.ok(h.get('run').innerHTML.includes('18.18'));assert.ok(!h.get('run').innerHTML.includes('333333.00'));
});

test('daily summary, call statistics leaderboard, dense composite view toggle and pagination summary render safely',async()=>{
 const h=harness();await settle();await settle();
 h.setData({
  run_today:{requests:20,success:15,errors:5,canceled:1,prompt_tokens:1000,output_tokens:2500,cached_tokens:500,cost_usd:0.45,cost_cny:3.25,avg_total_ms:3200,avg_first_ms:800,avg_attempt_ms:400,avg_tps:42.5},
  run_yesterday:{requests:16,success:12,errors:4,canceled:1,prompt_tokens:800,output_tokens:1600,cached_tokens:300,cost_usd:0.36,cost_cny:2.60,avg_total_ms:2800,avg_first_ms:700,avg_attempt_ms:350,avg_tps:38.4},
  leaderboard:{
   winners:[{username:'winner',success:9,most_used_model:'gemini-test'},{username:'runner-up',success:3,most_used_model:'gemini-test'}],
   rate_limits:[{username:'unlucky-friend',requests:8,total_429:19,max_single_429:7,max_wait_ms:23000,total_wait_ms:58000}],
   fastest:[{username:'speed-king',first_ms:310,model:'gemini-fast'},{username:'second-fast',first_ms:620,model:'gemini-fast'}],
   hardest:[{username:'prisoner',max_total_ms:45000,total_ms_sum:120000}],
   spending:[{username:'whale-user',cost_usd:2.5,cost_cny:18.0,max_cost_usd:0.85,max_cost_cny:6.12}]
  },
  history_total:55,history_page:1,history_limit:20,
  active_columns:[{id:'username',label:'用户ID',kind:'text'},{id:'model',label:'模型',kind:'text'},{id:'node_name',label:'节点名称',kind:'text'},{id:'state',label:'状态',kind:'text'},{id:'pvp_attempts',label:'PVP 次数',kind:'number'},{id:'rate_limits',label:'累计 429',kind:'number'}],
  active:[{username:'sunny-topic-ftq63',model:'抗截断-gemini-4-carbon',node_name:'0.47MB/s|🇪🇸ES5|C:解锁-ES  G:解锁-ES O:解锁-ES',state:'请求调度中',pvp_attempts:4,rate_limits:3}],
  table_layout:{active_ellipsis:{node_name:true},active_small_font:{model:true}}
 });
 await h.tick(5);
 assert.ok(h.get('load').innerHTML.includes('请求调度中'));
 assert.ok(h.get('load').innerHTML.includes('流式输出中'));
 assert.ok(!h.get('load').innerHTML.includes('PVP'));
 assert.ok(h.get('runToday').innerHTML.includes('75.00%'));
 assert.ok(h.get('runToday').innerHTML.includes('42.50'));
 assert.ok(h.get('runToday').innerHTML.includes('总请求次数'));
 assert.ok(h.get('runToday').innerHTML.includes('平均首包耗时'));
 assert.ok(!h.get('runToday').innerHTML.includes('PVP'));
 assert.ok(h.get('runYesterday').innerHTML.includes('75.00%'));
 assert.ok(h.get('runYesterday').innerHTML.includes('38.40'));
 assert.ok(h.get('runYesterday').innerHTML.includes('$0.36 / ¥2.60'));
 assert.ok(h.get('runYesterday').innerHTML.includes('0.70s'));
 const lb=h.get('leaderboard').innerHTML;
 assert.match(lb,/class="lb-board" data-lb-board="0"/);
 assert.ok(lb.includes('🏆 成功调用榜'));
 assert.ok(lb.includes('本日成功完成的请求次数最多'));
 assert.ok(lb.includes('使用最多的模型 gemini-test'));
 assert.ok(lb.includes('🔄 限流重试榜'));assert.ok(lb.includes('429共 19 次'));
 assert.ok(lb.includes('共 8 个请求 · 单次最高 429 为 7 次 · 最久等待 23.00s · 累计等待 58.00s'));
 assert.ok(lb.includes('⚡ 最快响应榜'));assert.ok(lb.includes('首包 0.31s'));assert.ok(lb.includes('当次使用的模型 gemini-fast'));
 assert.ok(lb.includes('⏱️ 最长耗时榜'));assert.ok(lb.includes('累计耗时 120.00s'));
 assert.ok(lb.includes('💰 累计消耗榜'));assert.ok(lb.includes('$2.50 / ¥18.00'));assert.ok(lb.includes('单次最高花费 $0.85 / ¥6.12'));
 assert.ok(!lb.includes('竞速'));
 assert.ok(!lb.includes('PVP'));
 assert.equal((lb.match(/class="lb-meta"/g)||[]).length,7);
 assert.ok(lb.includes('class="lb-row bar-gold" style="--lb-pct:100%"'));
 assert.ok(lb.includes('class="lb-row bar-gold" style="--lb-pct:33.3%"'));
 assert.ok(lb.includes('class="lb-row bar-green" style="--lb-pct:100%"'));
 assert.ok(lb.includes('class="lb-row bar-green" style="--lb-pct:50%"'));
 assert.ok(lb.includes('class="lb-row bar-red" style="--lb-pct:100%"'));
 assert.ok(lb.includes('class="lb-row bar-blue" style="--lb-pct:100%"'));
 h.get('lbTab4').events.click();assert.match(h.get('lbTab4').className,/active/);assert.equal(h.get('lbTab4').attrs['aria-selected'],'true');assert.equal(h.get('lbTab0').attrs['aria-selected'],'false');assert.equal(h.get('lbTab4').scrolledWith.block,'nearest');assert.equal(h.get('lbTab4').scrolledWith.inline,'nearest');
 assert.equal(h.get('historyTotal').textContent,'近24h共 55 条');
 assert.equal(h.get('historyPageInfo').textContent,'第 1 / 3 页');
 assert.ok(h.get('active').innerHTML.includes('field-username'));
 assert.ok(h.get('active').innerHTML.includes('field-node_name'));
 assert.ok(h.get('active').innerHTML.includes('总尝试次数'));
 assert.ok(!h.get('active').innerHTML.includes('PVP 次数'));
 assert.ok(h.get('active').innerHTML.includes('cell-ellipsis-3'));
 assert.ok(h.get('active').innerHTML.includes('cell-small-font'));

 // Default Run Overview scope is 'today'
 assert.equal(h.get('runScopeToday').attrs['aria-selected'],'true');
 assert.equal(h.get('runScopeYesterday').attrs['aria-selected'],'false');
 assert.equal(h.get('runScopeAll').attrs['aria-selected'],'false');
 assert.equal(h.get('runTodayPanel').hidden,false);
 assert.equal(h.get('runYesterdayPanel').hidden,true);
 assert.equal(h.get('runAllPanel').hidden,true);

 // Switch to 'yesterday' tab
 h.get('runScopeYesterday').events.click();
 assert.match(h.get('runScopeYesterday').className,/\bactive\b/);
 assert.equal(h.get('runScopeYesterday').attrs['aria-selected'],'true');
 assert.equal(h.get('runScopeToday').attrs['aria-selected'],'false');
 assert.equal(h.get('runTodayPanel').hidden,true);
 assert.match(h.get('runTodayPanel').className,/\bhidden\b/);
 assert.equal(h.get('runYesterdayPanel').hidden,false);
 assert.doesNotMatch(h.get('runYesterdayPanel').className,/\bhidden\b/);
 assert.equal(h.get('runAllPanel').hidden,true);

 // Switch to 'all' tab via click and back to 'today' via keyboard ArrowRight wrap
 h.get('runScopeAll').events.click();
 assert.equal(h.get('runScopeAll').attrs['aria-selected'],'true');
 assert.equal(h.get('runAllPanel').hidden,false);
 assert.equal(h.get('runYesterdayPanel').hidden,true);
 h.get('runScopeAll').events.keydown({key:'ArrowRight',preventDefault(){}});
 assert.equal(h.get('runScopeToday').attrs['aria-selected'],'true');
 assert.equal(h.get('runTodayPanel').hidden,false);
 assert.equal(h.get('runAllPanel').hidden,true);
});


test('public layout comes from admin settings with per-column overrides',async()=>{
 const h=harness();await settle();await settle();
 h.setData({table_layout:{row_height:-1,overflow_mode:'ellipsis1',shrink_long:true,active_ellipsis:{model:false},history_widths:{result:150}}});
 await h.tick(5);
 assert.match(h.get('active').innerHTML,/cell-small-font/);
 assert.doesNotMatch(h.get('active').innerHTML,/cell-ellipsis/);
 assert.match(h.get('history').innerHTML,/cell-ellipsis-1/);
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 assert.doesNotMatch(fs.readFileSync(path.join(assets,'public-status.html'),'utf8'),/toggleActiveColCfg|toggleHistoryColCfg/);
 const statusScript=fs.readFileSync(path.join(assets,'public-status.js'),'utf8');
 assert.doesNotMatch(statusScript.split('function html(')[1],/localStorage/);
 const inputs={
  '#pubLayoutRowHeight':{value:'-1'},
  '#pubLayoutOverflow':{value:'ellipsis1'},
  '#pubLayoutShrinkLong':{checked:true},
 };
 const ctx=vm.createContext({$:id=>inputs[id]||null,esc:String});
 vm.runInContext(fs.readFileSync(path.join(assets,'page-public.js'),'utf8'),ctx);
 ctx.hydrateColStudioState({public_table_layout:{active_ellipsis:{model:false}}});
 const saved=ctx.buildPublicTableLayoutPayload();
 assert.equal(saved.row_height,-1);
 assert.equal(saved.overflow_mode,'ellipsis1');
 assert.equal(saved.shrink_long,true);
 assert.equal(saved.active_ellipsis.model,false);
});


test('personal card reads local draft project ids without keys, supports manual queries, ranges, paging and XSS escaping',async()=>{
 const storeMap=new Map([[
  'gpp-credential-builder',
  JSON.stringify({
   version:1,
   access_key:'sk-never-send-secret',
   accounts:[
    {project_id:'proj-alpha',key:'AIza'+'NeverSendSecretKey1'},
    {project_id:'proj-beta',key:'AIza'+'NeverSendSecretKey2'},
    {project_id:'proj-alpha',key:'AIza'+'NeverSendSecretKey3'}
   ]
  })
 ]]);
 const localStorage={
  getItem:k=>storeMap.has(k)?storeMap.get(k):null,
  setItem:(k,v)=>storeMap.set(k,String(v)),
  removeItem:k=>storeMap.delete(k)
 };
 const elements=new Map(),timers=new Map(),personalCalls=[];
 let next=0,clock=10000;
 const makeEl=id=>{
  const el={
   id,value:id==='personalHistoryLimit'?'10':'',textContent:'',className:'',hidden:false,disabled:false,writes:0,attrs:{},events:{},
   addEventListener(name,fn){this.events[name]=fn;},
   setAttribute(k,v){this.attrs[k]=v;},
   set innerHTML(v){this.html=v;this.writes++;},
   get innerHTML(){return this.html||'';}
  };
  return el;
 };
 const get=id=>{if(!elements.has(id))elements.set(id,makeEl(id));return elements.get(id);};
 const personalPayloads=[];
 let mockResp={
  found:true,range:'today',since_ms:1000,updated_at:10000,merged_count:2,
  identities:[{label:'<img onerror=xss>',nickname:'<b>nickXSS</b>',matched_by:'project_id'},{label:'proj-beta',nickname:'beta-nick',matched_by:'project_id'},{label:'nick-only',matched_by:'nickname'}],
  display_names:['proj-alpha','proj-beta'],
  summary:{requests:5,success:4,errors:1,canceled:1,prompt_tokens:100,output_tokens:250,cached_tokens:20,thought_tokens:30,cost_usd:1.5,cost_cny:10.8,avg_total_ms:2000,avg_first_ms:400,avg_attempt_ms:250,avg_tps:88.5,min_first_ms:200,fastest_model:'gemini-4-argon',total_429:3,max_single_429:2,total_wait_ms:1200,continuation_triggered:1,continuation_segments:2,anti_truncate_requests:2,models:[{model:'<script>bad</script>',requests:5,success:4,prompt_tokens:100,output_tokens:250,thought_tokens:30,cost_usd:1.5,cost_cny:10.8,avg_first_ms:400,avg_tps:88.5,total_429:3}]},
  today_ranks:{winners:{rank:1,total:3,success:4,most_used_model:'gemini-4-argon'},rate_limits:{rank:2,total:3,total_429:3,requests:5,max_single_429:2,total_wait_ms:1200},fastest:{rank:1,total:3,first_ms:200,model:'gemini-4-argon'},hardest:{rank:0,total:2},spending:{rank:1,total:2,cost_usd:1.5,cost_cny:10.8}},
  active:[{username:'proj-alpha',model:'gemini-4-argon'}],
  active_columns:[{id:'username',label:'用户ID',kind:'text'},{id:'model',label:'模型',kind:'text'}],
  active_count:1,output_count:1,
  history:[{username:'proj-beta',result:'成功'}],
  history_total:25,history_page:1,history_limit:10,
  history_columns:[{id:'username',label:'用户ID',kind:'text'},{id:'result',label:'结果',kind:'text'}]
 };
 const statusPayload={
  refresh:{pause_when_unfocused:true},updated_at:10000,history_available:true,
  run:{since:1,requests:10,success:8,errors:2,canceled:1},
  run_today:{since:1,requests:5,success:4,errors:1,canceled:1},
  policy:{enabled:true,retry_interval_seconds:1,switch_after_429:4},
  leaderboard:{winners:[{username:'proj-alpha',success:4,most_used_model:'gemini-4-argon'}]},
  winners:[{id:'w1',username:'proj-alpha',model:'gemini-4-argon',first_ms:200,won_at:9000,expires_at:69000}],
  active:[{username:'proj-alpha',model:'gemini-4-argon',elapsed_ms:1000}],
  active_columns:[{id:'username',label:'用户ID',kind:'text'},{id:'model',label:'模型',kind:'text'}],
  history:[{username:'proj-beta',result:'成功'}],
  history_columns:[{id:'username',label:'用户ID',kind:'text'},{id:'result',label:'结果',kind:'text'}]
 };
 const ctx=vm.createContext({
  document:{hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],addEventListener(){}},
  window:{localStorage,addEventListener(){}},
  Date:Object.assign(function(...a){return new Date(...(a.length?a:[clock]));},{now:()=>clock}),
  AbortController,
  setTimeout:(fn,delay)=>{timers.set(++next,{fn,at:clock+delay});return next;},
  clearTimeout:id=>timers.delete(id),
  fetch:async(url,options)=>{
   if(url==='/status/personal'){
    assert.equal(options.method,'POST');
    assert.equal(options.credentials,'omit');
    assert.ok(!options.body.includes('AIzaNeverSendSecretKey'));
    assert.ok(!options.body.includes('sk-never-send-secret'));
     const body=JSON.parse(options.body);
     personalCalls.push(url);
     personalPayloads.push(body);
     const extraRange=body.range==='yesterday'?{since_ms:mockResp.since_ms,until_ms:mockResp.until_ms}:body.range==='today'?{since_ms:mockResp.since_ms}:{};
     return {ok:true,status:200,json:async()=>({...mockResp,...extraRange,range:body.range,history_page:body.page,history_limit:body.limit})};
    }
    return {ok:true,status:200,json:async()=>statusPayload};
  }
 });
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.js'),'utf8'),ctx);
 await settle();await settle();

 assert.equal(personalPayloads.length,1);
 assert.deepEqual(Array.from(personalPayloads[0].queries),['proj-alpha','proj-beta']);
 assert.equal(personalPayloads[0].range,'today');
 assert.equal(get('personalEmpty').hidden,true);
 assert.equal(get('personalBody').hidden,false);
 assert.equal(get('personalHeadActions').hidden,false);
 assert.ok(get('personalUpdated').textContent.startsWith('更新于 '));
 assert.equal(get('personalDraftBtn').hidden,false);
 assert.equal(get('personalBadge').textContent,'识别到 2 项');
 assert.ok(get('personalTags').innerHTML.includes('&lt;img onerror=xss&gt;'));
 assert.ok(get('personalTags').innerHTML.includes('昵称：&lt;b&gt;nickXSS&lt;/b&gt;'));
 assert.ok(!get('personalTags').innerHTML.includes('<img'));
 assert.ok(!get('personalTags').innerHTML.includes('<b>'));
 assert.ok(get('personalTags').innerHTML.includes('proj-beta'));
 assert.ok(get('personalTags').innerHTML.includes('昵称：beta-nick'));
 assert.ok(!get('personalTags').innerHTML.includes('昵称：nick-only'));
 assert.ok(get('personalModels').innerHTML.includes('&lt;script&gt;bad&lt;/script&gt;'));
 assert.ok(!get('personalModels').innerHTML.includes('<script>'));
 assert.ok(get('personalModels').innerHTML.includes('<th>花费</th>'));
 assert.ok(!get('personalModels').innerHTML.includes('<th>估算花费</th>'));
 const ranksHtml=get('personalRanks').innerHTML;
 assert.ok(ranksHtml.includes('第 1 / 3 名'));
 assert.ok(ranksHtml.includes('使用 gemini-4-argon 最多'));
 assert.ok(ranksHtml.includes('使用 gemini-4-argon 达成'));
 assert.ok(ranksHtml.includes('累计耗时 '));
 assert.ok(ranksHtml.includes('累计花费'));
 for(const oldRankText of ['常用 ','当次模型 ','累计成功耗时 ','本日累计估算花费']){
  assert.ok(!ranksHtml.includes(oldRankText),'unexpected old rank copy '+oldRankText);
 }
 const metricsHtml=get('personalMetrics').innerHTML;
 for(const label of ['请求次数','成功','失败（含取消）','成功率（含取消）','累计输入token','累计输出token','累计缓存token','累计花费','平均首包耗时','平均TTFT','平均总耗时','平均TPS']){
  assert.ok(metricsHtml.includes(`<span>${label}</span>`),'missing metric '+label);
 }
 for(const removed of ['服务PVP人次','平均PVP时长','其中抗截断','最快 ','长解码续传','思考 Token','累计 429','请求总数','估算花费','平均总首字','平均尝试首字','加权平均 TPS']){
  assert.ok(!metricsHtml.includes(removed),'unexpected removed metric '+removed);
 }
 assert.ok(metricsHtml.includes('80.00%'));
 assert.ok(metricsHtml.includes('88.50'));
 assert.equal(get('personalHistPageInfo').textContent,'第 1 / 3 页');
 assert.ok(get('winners').innerHTML.includes('winner-entry is-me'));
 assert.ok(!get('winners').innerHTML.includes('me-pill'));
 assert.ok(get('leaderboard').innerHTML.includes('lb-row is-me'));
 assert.ok(!get('leaderboard').innerHTML.includes('me-pill'));
 assert.match(get('active').innerHTML,/<tr[^>]*class="[^"]*\bis-me\b/);
 assert.match(get('history').innerHTML,/<tr[^>]*class="[^"]*\bis-me\b/);
 assert.ok(get('personalHistory').innerHTML.includes('proj-beta'));
 assert.ok(!get('personalHistory').innerHTML.includes('is-me'));
 assert.equal(elements.has('personalActive'),false);

 // Manual refresh button enforces a 5-second cooldown with muted disabled state only (no countdown text)
 const callsBeforeRefresh=personalCalls.length;
 get('personalRefreshBtn').events.click();
 await settle();
 assert.equal(personalCalls.length,callsBeforeRefresh+1);
 assert.equal(get('personalRefreshBtn').disabled,true);
 assert.equal(get('personalRefreshBtn').textContent,'点击刷新');

 const advanceMs=ms=>{
  const target=clock+ms;
  while(true){
   const due=[...timers].filter(([,item])=>item.at<=target).sort((a,b)=>a[1].at-b[1].at);
   if(!due.length)break;
   const [id,item]=due[0];
   timers.delete(id);
   clock=item.at;
   item.fn();
  }
  clock=target;
 };
 advanceMs(2000);
 assert.equal(get('personalRefreshBtn').disabled,true);
 assert.equal(get('personalRefreshBtn').textContent,'点击刷新');
 get('personalRefreshBtn').events.click();
 await settle();
 assert.equal(personalCalls.length,callsBeforeRefresh+1);

 // Range buttons have NO cooldown even during refresh cooldown, and do not trigger refresh cooldown themselves
 get('pRange30d').events.click();
 await settle();await settle();
 assert.equal(get('pRange30d').disabled,false);
 assert.equal(personalPayloads.at(-1).range,'30d');
 assert.equal(get('pRange30d').attrs['aria-selected'],'true');
 assert.equal(get('pRangeToday').attrs['aria-selected'],'false');
 assert.equal(personalCalls.length,callsBeforeRefresh+2);
 assert.equal(get('personalRefreshBtn').disabled,true);

 advanceMs(3000);
 assert.equal(get('personalRefreshBtn').disabled,false);
 assert.equal(get('personalRefreshBtn').textContent,'点击刷新');

 get('pRange7d').events.click();
 await settle();await settle();
 assert.equal(personalPayloads.at(-1).range,'7d');
 assert.equal(get('pRange7d').attrs['aria-selected'],'true');
 assert.equal(get('personalRefreshBtn').disabled,false);

 // Yesterday personal range tab requests range='yesterday' and renders exact time window or fallback copy
 mockResp.since_ms=1765843200000;
 mockResp.until_ms=1765929600000;
 get('pRangeYesterday').events.click();
 await settle();await settle();
 assert.equal(personalPayloads.at(-1).range,'yesterday');
 assert.equal(get('pRangeYesterday').attrs['aria-selected'],'true');
 assert.match(get('pRangeYesterday').className,/\bactive\b/);
 assert.equal(get('pRange7d').attrs['aria-selected'],'false');
 assert.ok(get('personalPeriod').textContent.startsWith('昨日统计（') && get('personalPeriod').textContent.includes(' 至 '));

 // Fallback copy when until_ms is omitted
 mockResp.until_ms=undefined;
 get('pRangeToday').events.click();
 await settle();await settle();
 get('pRangeYesterday').events.click();
 await settle();await settle();
 assert.equal(get('personalPeriod').textContent,'上一完整统计日（UTC+8 前一日早 8 点至今日早 8 点）');

 // Keyboard navigation order across all 5 personal range tabs: today -> yesterday -> 7d -> 30d -> all
 let focusedId='';
 for(const id of ['pRangeToday','pRangeYesterday','pRange7d','pRange30d','pRangeAll']){
  get(id).focus=()=>{focusedId=id;};
 }
 get('pRangeToday').events.keydown({key:'ArrowRight',preventDefault(){}});
 assert.equal(focusedId,'pRangeYesterday');
 get('pRangeYesterday').events.keydown({key:'ArrowRight',preventDefault(){}});
 assert.equal(focusedId,'pRange7d');

 const callsBeforeFinalRefresh=personalCalls.length;
 get('personalRefreshBtn').events.click();
 await settle();
 assert.equal(personalCalls.length,callsBeforeFinalRefresh+1);
 assert.equal(get('personalRefreshBtn').disabled,true);

 // Secret guard must block without issuing network call
 const callsBeforeBad=personalCalls.length;
 for(const badSecret of ['AIza'+'SySecretKeyLeakCheck','vxe1.sealedPacketSecret','vpub1.serverPublicKey','vpriv1.serverPrivateKey']){
  get('personalQueryInput').value=badSecret;
  get('personalQueryBtn').events.click();
  await settle();
  assert.equal(personalCalls.length,callsBeforeBad);
  assert.ok(get('personalMessage').className.includes('error'));
 }

 get('personalHistNext').events.click();
 await settle();await settle();
 assert.equal(personalPayloads.at(-1).page,2);

 // Manual query persists to personal storage, clear removes only personal storage without deleting credential draft
 get('personalQueryInput').value='nickA, nickB\nproj-alpha';
 get('personalQueryBtn').events.click();
 await settle();await settle();
 assert.deepEqual(Array.from(personalPayloads.at(-1).queries),['nickA','nickB','proj-alpha']);
 assert.ok(storeMap.has('gpp_status_personal'));

 get('personalClearBtn').events.click();
 await settle();
 assert.equal(storeMap.has('gpp_status_personal'),false);
 assert.equal(storeMap.has('gpp-credential-builder'),true);
 assert.equal(get('personalBody').hidden,true);
 assert.equal(get('personalEmpty').hidden,false);
 assert.equal(get('personalHeadActions').hidden,false);
 assert.equal(get('personalClearBtn').hidden,false);
 assert.equal(get('personalDraftBtn').hidden,false);
 assert.equal(get('personalUpdated').textContent,'');
 assert.equal(get('personalRefreshBtn').disabled,false);
 assert.equal(get('personalRefreshBtn').textContent,'点击刷新');
});

test('lobby notice is first section, policy is second, followed by load, winners, leaderboard, personal, overview and history',()=>{
 const page=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.html'),'utf8');
 const main=page.slice(page.indexOf('<main>'),page.indexOf('</main>'));
 const sections=[...main.matchAll(/<section\b[^>]*>[\s\S]*?<\/section>/g)].map(m=>m[0]);
 assert.ok(sections.length>=9);
 assert.ok(sections[0].includes('id="lobbyNotice"') && sections[0].includes('📢 大厅广播'));
 assert.ok(sections[1].includes('id="policy"') && sections[1].includes('⚙️ 当前调度与重试策略'));
 assert.ok(sections[2].includes('id="load"') && sections[2].includes('⚡ 当前负载'));
 assert.ok(sections[3].includes('id="winners"') && sections[3].includes('⚡ 近期最快响应（60s）'));
 assert.ok(sections[5].includes('id="leaderboard"') && sections[5].includes('🏆 调用统计排行'));
 const lbPos=page.indexOf('id="leaderboard"'),personalPos=page.indexOf('id="personalCard"'),overviewPos=page.indexOf('id="overviewPanels"'),historyPos=page.indexOf('id="history"');
 assert.ok(lbPos>0 && personalPos>lbPos && overviewPos>personalPos && historyPos>overviewPos);
 assert.doesNotMatch(page.slice(historyPos,page.indexOf('</main>')),/<section/);
});

test('public status and credential copy updates, badge removals, policy order and non-JSON fallback hold',async()=>{
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 const statusHtml=fs.readFileSync(path.join(assets,'public-status.html'),'utf8');
 assert.ok(statusHtml.includes('<title>实时状态与监控大厅 · Gemini Platform Proxy</title>'));
 assert.ok(statusHtml.includes('<h1>实时状态与监控大厅 · Gemini Platform Proxy</h1>'));
 assert.ok(statusHtml.includes('<h2 id="personalCardTitle">👤 个人调用统计 '));
 assert.ok(statusHtml.includes('实时状态与监控大厅'));
 assert.ok(statusHtml.includes('点击此处前往实时状态大厅'));
 assert.ok(!/PVP|pvp|竞速|观战大厅|个人战绩/.test(statusHtml));
 assert.ok(!statusHtml.includes('个人战绩 · 我的数据'));
 assert.ok(!statusHtml.includes('绝不读取或发送任何 Key'));
 assert.ok(statusHtml.includes('可点击「读取本机配置」自动填入，也可手动输入多个 Project ID 或昵称进行查询。Project ID 或昵称之间以英文逗号或空格分隔。'));
 assert.ok(!statusHtml.includes('You Should Know Me'));
 assert.ok(statusHtml.includes('🏆 本日榜单排名'));
 assert.ok(!statusHtml.includes('本日五榜即时排名'));
 assert.ok(statusHtml.includes('ℹ️ 个人数据'));
 assert.ok(!statusHtml.includes('📊 数据概况'));
 assert.ok(!statusHtml.includes('个人战绩汇总'));
 assert.ok(statusHtml.includes('🔍 模型用量分布'));
 assert.ok(!statusHtml.includes('🤖 模型用量分布'));
 assert.ok(statusHtml.includes('📊 大厅数据'));
 assert.ok(!statusHtml.includes('📊 运行概况'));
 assert.ok(!statusHtml.includes('id="toggleRunScope"'));
 assert.ok(statusHtml.includes('id="pRangeYesterday"'));
 assert.ok(statusHtml.indexOf('id="pRangeToday"')<statusHtml.indexOf('id="pRangeYesterday"') && statusHtml.indexOf('id="pRangeYesterday"')<statusHtml.indexOf('id="pRange7d"'));
 assert.ok(statusHtml.includes('id="runScopeToday"') && statusHtml.includes('id="runScopeYesterday"') && statusHtml.includes('id="runScopeAll"'));
 assert.ok(statusHtml.includes('id="runYesterdayPanel"') && statusHtml.includes('📅 昨日调用汇总') && statusHtml.includes('id="runYesterday"'));
 assert.ok(statusHtml.indexOf('id="runTodayPanel"')<statusHtml.indexOf('id="runYesterdayPanel"') && statusHtml.indexOf('id="runYesterdayPanel"')<statusHtml.indexOf('id="runAllPanel"'));
 assert.ok(statusHtml.includes('📜 请求记录'));
 assert.ok(!statusHtml.includes('我的请求记录'));
 assert.ok(!statusHtml.includes('personalActiveBlock'));
 assert.ok(!statusHtml.includes('id="personalActive"'));
 assert.ok(!statusHtml.includes('我的在途请求'));
 const cardTitlePos=statusHtml.indexOf('id="personalCardTitle"');
 const headActionsPos=statusHtml.indexOf('id="personalHeadActions"');
 const updatedPos=statusHtml.indexOf('id="personalUpdated"');
 const refreshBtnPos=statusHtml.indexOf('id="personalRefreshBtn"');
 const queryInputPos=statusHtml.indexOf('id="personalQueryInput"');
 const dataOverviewPos=statusHtml.indexOf('ℹ️ 个人数据');
 const rangeTabsPos=statusHtml.indexOf('class="personal-range-tabs"');
 const personalMetricsPos=statusHtml.indexOf('id="personalMetrics"');
 assert.ok(cardTitlePos>0 && headActionsPos>cardTitlePos && updatedPos>headActionsPos && refreshBtnPos>updatedPos && queryInputPos>refreshBtnPos);
 assert.ok(statusHtml.includes('id="personalRefreshBtn">点击刷新</button>'));
 assert.ok(dataOverviewPos>queryInputPos && rangeTabsPos>dataOverviewPos && personalMetricsPos>rangeTabsPos);

 const credHtml=fs.readFileSync(path.join(assets,'credential-builder.html'),'utf8');
 assert.ok(!credHtml.includes('随你所好'));
 assert.ok(!credHtml.includes('代理配置在本机生成'));
 assert.ok(credHtml.includes('点击此处前往实时状态大厅'));
 assert.ok(credHtml.includes('连接并获取模型列表，选择所需模型即可开始调用！'));
 assert.ok(!/PVP|pvp|竞速|观战大厅/.test(credHtml));
 assert.ok(credHtml.includes('<form id="builder" autocomplete="off">'));
 assert.ok(credHtml.includes('↓↓↓这个内容绝对不能泄露给其它人↓↓↓'));
 assert.ok(credHtml.includes('↑↑↑这个内容绝对不能泄露给其它人↑↑↑'));

 const backendFields=fs.readFileSync(path.join(__dirname,'../internal/infra/config/public_status.go'),'utf8');
 const publicJs=fs.readFileSync(path.join(assets,'page-public.js'),'utf8');
 assert.ok(backendFields.includes('{"current_wait_ms", "排队时间", "waiting"}'));
 assert.ok(publicJs.includes("['current_wait_ms', '排队时间']") || publicJs.includes('["current_wait_ms", "排队时间"]'));
 assert.ok(!backendFields.includes('当前排队时间'));
 assert.ok(!publicJs.includes('当前排队时间'));
 assert.ok(publicJs.includes('每行填写一段需要从公开状态页节点名称中剥离的文字，仅影响公开页面展示。'));
 assert.ok(!publicJs.includes('example-provider@nodes'));

 const h=harness();await settle();await settle();
 const policyHtml=h.get('policy').innerHTML;
 const lobbyStatusPos=policyHtml.indexOf('大厅状态：');
 const locationPos=policyHtml.indexOf('location：');
 assert.ok(lobbyStatusPos>=0 && locationPos>lobbyStatusPos);
 assert.ok(policyHtml.includes('大厅状态：</span>正在营业'));
 assert.ok(!policyHtml.includes('已启用'));
 assert.ok(policyHtml.includes('大厅容纳在途请求上限：'));
 assert.ok(!policyHtml.includes('大厅容纳请求上限：'));
 assert.ok(!policyHtml.includes('服务状态：'));
 assert.ok(!policyHtml.includes('入站并发上限：'));

 // Queue timeouts sit at the VERY END of policy rules: default queue timeout first, followed by per-model timeouts
 h.setData({
  policy:{
   enabled:true,
   version:'v3.1.0',
   retry_interval_seconds:3,
   switch_after_429:8,
   attempt_wait_timeout_seconds:45,
   stream_idle_timeout_seconds:20,
   response_idle_timeout_seconds:300,
   winner_timeout_seconds:180,
   max_concurrent:64,
   thinking_level:'medium',
   tool_name:'anti_trunc',
   model_queue_timeouts:[
    {model:'gemini-4-carbon',seconds:180},
    {model:'gemini-nano-banana-3',seconds:90}
   ]
  }
 });
 await h.tick(5);
 const queuePolicyHtml=h.get('policy').innerHTML;
 const toolPos=queuePolicyHtml.indexOf('抗截断工具名：');
 const defWaitPos=queuePolicyHtml.indexOf('默认排队超时（仅流式）：</span>45 秒');
 const m1WaitPos=queuePolicyHtml.indexOf('gemini-4-carbon 排队超时（仅流式）：</span>180 秒');
 const m2WaitPos=queuePolicyHtml.indexOf('gemini-nano-banana-3 排队超时（仅流式）：</span>90 秒');
 assert.ok(toolPos>0 && defWaitPos>toolPos, 'default queue timeout must appear after all non-queue policy items');
 assert.ok(m1WaitPos>defWaitPos && m2WaitPos>m1WaitPos, 'per-model queue timeouts must follow default queue timeout in order');

 h.setData({policy:{enabled:false,retry_interval_seconds:3,switch_after_429:3,max_concurrent:0}});await h.tick(5);
 const closedPolicyHtml=h.get('policy').innerHTML;
 assert.ok(closedPolicyHtml.includes('大厅状态：</span>已经关门'));
 assert.ok(!closedPolicyHtml.includes('已停用'));

 const els=new Map();
 const get=id=>{if(!els.has(id))els.set(id,{id,value:'',textContent:'',className:'',hidden:false,disabled:false,attrs:{},events:{},addEventListener(n,f){this.events[n]=f;},setAttribute(k,v){this.attrs[k]=v;}});return els.get(id);};
 const ctx=vm.createContext({
  document:{hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],addEventListener(){}},
  window:{addEventListener(){}},
  Date:Object.assign(function(...a){return new Date(...(a.length?a:[10000]));},{now:()=>10000}),
  AbortController,
  setTimeout:()=>1,
  clearTimeout(){},
  fetch:async url=>url==='/status/personal'
   ?{ok:true,status:200,text:async()=>'<!doctype html><html>redirected</html>'}
   :{ok:true,status:200,json:async()=>({refresh:{pause_when_unfocused:true},updated_at:10000,run:{since:1,requests:0,success:0,errors:0,canceled:0},policy:{enabled:true,retry_interval_seconds:3,switch_after_429:3},active:[],history:[]})}
 });
 vm.runInContext(fs.readFileSync(path.join(assets,'public-status.js'),'utf8'),ctx);
 await settle();await settle();
 get('personalQueryInput').value='proj-test';
 get('personalQueryBtn').events.click();
 await settle();await settle();
 assert.ok(get('personalMessage').className.includes('error'));
 assert.ok(get('personalMessage').textContent.includes('查询接口返回非 JSON 响应'));
 assert.ok(!get('personalMessage').textContent.includes('Unexpected token'));
});

test('cards wrap naturally without hover-only reliance, native row detail dialog opens/copies, and leaderboard uses sidebar + bar fill',async()=>{
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 const statusHtml=fs.readFileSync(path.join(assets,'public-status.html'),'utf8').replace(/\r\n/g,'\n');
 const statusCss=fs.readFileSync(path.join(assets,'public-status.css'),'utf8').replace(/\r\n/g,'\n');

 // Left sidebar + right leaderboard structure & CSS checks
 assert.ok(statusHtml.includes('class="lb-layout"'));
 assert.ok(!statusHtml.includes('<aside'));
 assert.ok(statusHtml.includes('<div class="lb-sidebar">'));
 assert.ok(statusHtml.includes('role="tab"'));
 assert.ok(statusHtml.includes('aria-selected="true"'));
 assert.ok(statusHtml.indexOf('class="lb-sidebar"')<statusHtml.indexOf('id="leaderboard"'));
 assert.ok(statusHtml.includes('成功的请求中耗时最长'));
 assert.ok(!statusHtml.includes('成功耗时最长'));
 assert.ok(statusCss.includes('grid-template-columns: 320px minmax(0, 1fr);'));
 assert.ok(statusCss.includes('padding: 11px 38px 11px 28px;'));
 assert.ok(statusCss.includes('padding-right: 10px;'));
 assert.ok(statusCss.includes('width: var(--lb-pct, 0%);'));
 assert.ok(statusCss.includes('@media (max-width: 1080px)'));
 assert.ok(statusCss.includes('@media (max-width: 900px)'));
 assert.ok(!statusCss.includes('--lb-fade-'));
 assert.ok(!statusCss.includes('animation-timeline'));
 {
  const idx=statusCss.indexOf('@media (max-width: 900px)');
  const end=statusCss.indexOf('@media (max-width: 768px)',idx);
  const block=statusCss.slice(idx,end);
  assert.ok(block.includes('.lb-tabs') && block.includes('flex-wrap: wrap;') && block.includes('overflow: visible;'));
 }
 assert.ok(statusCss.includes('overflow-x: auto;'));
 {
  const idx=statusCss.indexOf('.lb-sidebar {');
  assert.ok(idx>=0,'missing .lb-sidebar');
  const block=statusCss.slice(idx,statusCss.indexOf('}',idx));
  assert.ok(block.includes('position: static;') && block.includes('transform: none;'),'.lb-sidebar must isolate from admin aside drawer');
 }
 {
  const idx=statusCss.indexOf('.personal-model-table table {');
  assert.ok(idx>=0,'missing .personal-model-table table');
  const block=statusCss.slice(idx,statusCss.indexOf('}',idx));
  assert.ok(block.includes('width: max-content;') && block.includes('min-width: 100%;'));
 }
 assert.ok(statusCss.includes('.personal-model-table table th,\n.personal-model-table table td {\n  white-space: nowrap;'));
 {
  const idx=statusCss.indexOf('.personal-model-name {');
  assert.ok(idx>=0,'missing .personal-model-name');
  const block=statusCss.slice(idx,statusCss.indexOf('}',idx));
  assert.ok(block.includes('white-space: nowrap;') && !block.includes('overflow-wrap: anywhere'));
 }
 assert.ok(statusCss.indexOf('@media (max-width: 650px) {\n  .personal-model-table table th')>statusCss.indexOf('.personal-model-table table td {'));

 // Native <dialog> attributes & scroll-containment rules without extra toolbar clutter
 assert.ok(statusHtml.includes('<dialog id="rowDetailModal" class="detail-dialog glass" closedby="any" aria-labelledby="rowDetailTitle">'));
 assert.ok(!statusHtml.includes('role="dialog"') || statusHtml.indexOf('id="rowDetailModal"')>statusHtml.lastIndexOf('role="dialog"'));
 assert.ok(!statusHtml.includes('展开全部'));
 assert.ok(statusCss.includes('dialog.detail-dialog[open]'));
 assert.ok(statusCss.includes('overscroll-behavior: contain;'));
 assert.ok(!statusCss.includes('.detail-trigger'));
 assert.ok(!statusCss.includes('underline dashed'));
 {
  const idx=statusCss.indexOf('.pvp-state.pvp-green');
  assert.ok(idx>=0,'missing .pvp-state.pvp-green');
  const block=statusCss.slice(idx,statusCss.indexOf('}',idx));
  assert.ok(!block.includes('box-shadow'),'.pvp-state.pvp-green must not render outer glow box-shadow');
 }
 for(const sel of ['.metric span','.winner-entry strong','.lb-user','.personal-rank-val']){
  const idx=statusCss.indexOf(sel);
  assert.ok(idx>=0,'missing selector '+sel);
  const block=statusCss.slice(idx,statusCss.indexOf('}',idx));
  assert.ok(block.includes('overflow-wrap: anywhere') && block.includes('word-break: break-word'),sel+' must wrap naturally');
 }

 // Card elements omit redundant hover titles; table rows show detail-trigger & open native modal on click
 const els=new Map();const copied=[];
 const get=id=>{
  if(!els.has(id)){
   const el={
    id,value:'',textContent:'',className:'',hidden:false,disabled:false,open:false,attrs:{},events:{},
    addEventListener(n,f){(this.events[n]=this.events[n]||[]).push(f);},
    setAttribute(k,v){this.attrs[k]=v;},
    showModal(){this.open=true;},
    close(){this.open=false;},
    set innerHTML(v){this.html=v;},
    get innerHTML(){return this.html||'';}
   };
   els.set(id,el);
  }
  return els.get(id);
 };
 const ctx=vm.createContext({
  document:{hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],addEventListener(){}},
  window:{getSelection:()=>'',addEventListener(){}},
  navigator:{clipboard:{writeText:async text=>copied.push(text)}},
  Date:Object.assign(function(...a){return new Date(...(a.length?a:[10000]));},{now:()=>10000}),
  AbortController,
  setTimeout:fn=>1,
  clearTimeout(){},
  fetch:async()=>({
   ok:true,status:200,
   json:async()=>({
    refresh:{pause_when_unfocused:true},updated_at:10000,history_available:true,
    run:{since:1,requests:1,success:1,errors:0,canceled:0},
    run_today:{since:1,requests:1,success:1,errors:0,canceled:0},
    policy:{enabled:true,retry_interval_seconds:3,switch_after_429:3},
    winners:[{id:'w1',username:'very-long-winner-name-without-title',model:'gemini-4-argon',first_ms:210,won_at:9500,expires_at:69500}],
    leaderboard:{
     winners:[{username:'very-long-winner-name-without-title',success:5,most_used_model:'gemini-4-argon'}],
     spending:[{username:'very-long-winner-name-without-title',cost_usd:12.5,cost_cny:90,max_cost_usd:4.2,max_cost_cny:30.24}]
    },
    active_columns:[{id:'node_name',label:'节点名称',kind:'text'},{id:'finish_reason',label:'结束原因',kind:'finish'}],
    active:[{node_name:'very-long-node-name-over-fourteen-chars',finish_reason:{label:'HTTP 302',detail:''}}],
    history_columns:[{id:'node_name',label:'节点名称',kind:'text'},{id:'finish_reason',label:'结束原因',kind:'finish'}],
    history:[{node_name:'very-long-node-name-over-fourteen-chars',finish_reason:{label:'上游取消',detail:'upstream <raw> error'}}],
    table_layout:{overflow_mode:'ellipsis1'}
   })
  })
 });
 vm.runInContext(fs.readFileSync(path.join(assets,'public-status.js'),'utf8'),ctx);
 await settle();await settle();

 assert.ok(!get('winners').innerHTML.includes('title='));
 assert.ok(!get('leaderboard').innerHTML.includes('title='));
 assert.ok(get('leaderboard').innerHTML.includes('单次最高花费 $4.20 / ¥30.24'));
 assert.ok(!get('runToday').innerHTML.includes('title='));
 assert.ok(!get('active').innerHTML.includes('detail-trigger'));
 assert.ok(!get('history').innerHTML.includes('detail-trigger'));
 assert.ok(get('history').innerHTML.includes('class="detail-row"'));

 const fakeTr={dataset:{detailTable:'history',detailIdx:'0'}};
 for(const fn of get('history').events.click||[]){
  fn({target:{closest:sel=>sel==='tr[data-detail-table]'?fakeTr:null}});
 }
 assert.equal(get('rowDetailModal').open,true);
 assert.ok(get('rowDetailBody').innerHTML.includes('very-long-node-name-over-fourteen-chars'));
 assert.ok(get('rowDetailBody').innerHTML.includes('<div class="detail-reason-raw">upstream &lt;raw&gt; error</div>'));
 assert.ok(get('rowDetailBody').innerHTML.includes('class="finish-error">上游取消</span>'));

 for(const fn of get('copyRowDetailBtn').events.click||[])await fn();
 assert.equal(copied.length,1);
 assert.ok(copied[0].includes('upstream <raw> error'));

 for(const fn of get('closeRowDetailBtn').events.click||[])fn();
 assert.equal(get('rowDetailModal').open,false);
});

test('personal action buttons stay visible without local drafts and mobile/narrow responsive + strong leaderboard bars hold',async()=>{
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 const statusHtml=fs.readFileSync(path.join(assets,'public-status.html'),'utf8').replace(/\r\n/g,'\n');
 const statusCss=fs.readFileSync(path.join(assets,'public-status.css'),'utf8').replace(/\r\n/g,'\n');

 // HTML contract: all 4 personal query buttons visible upfront; tables keyboard-focusable regions
 assert.ok(statusHtml.includes('<div id="personalHeadActions" class="personal-head-actions">'));
 assert.ok(!statusHtml.includes('id="personalHeadActions" class="personal-head-actions" hidden'));
 assert.ok(statusHtml.includes('id="personalDraftBtn">读取本机配置</button>'));
 assert.ok(!statusHtml.includes('id="personalDraftBtn" hidden'));
 assert.ok(statusHtml.includes('id="personalClearBtn">清空</button>'));
 assert.ok(!statusHtml.includes('id="personalClearBtn" hidden'));
 assert.ok(statusHtml.includes('<div id="active" class="table" tabindex="0" role="region" aria-label="在途请求列表"></div>'));
 assert.ok(statusHtml.includes('<div id="history" class="table" tabindex="0" role="region" aria-label="最近完成的请求列表"></div>'));

 // Fresh/mobile browser without localStorage draft: all buttons remain visible and actionable
 const els=new Map();
 const get=id=>{
  if(!els.has(id)){
   els.set(id,{
    id,value:id==='personalHistoryLimit'?'10':'',textContent:'',className:'',hidden:false,disabled:false,attrs:{},events:{},
    addEventListener(n,f){(this.events[n]=this.events[n]||[]).push(f);},
    setAttribute(k,v){this.attrs[k]=v;},
    set innerHTML(v){this.html=v;},
    get innerHTML(){return this.html||'';}
   });
  }
  return els.get(id);
 };
 const personalRequests=[];
 let foundFlag=false;
 const ctx=vm.createContext({
  document:{hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],addEventListener(){}},
  window:{localStorage:{getItem:()=>null,setItem(){},removeItem(){}},addEventListener(){}},
  Date:Object.assign(function(...a){return new Date(...(a.length?a:[10000]));},{now:()=>10000}),
  AbortController,
  setTimeout:()=>1,
  clearTimeout(){},
  fetch:async(url,opts)=>{
   if(url==='/status/personal'){
    const body=JSON.parse(opts.body);
    personalRequests.push(body);
    return {ok:true,status:200,json:async()=>({found:foundFlag,warnings:foundFlag?[]:['未找到对应记录']})};
   }
   return {ok:true,status:200,json:async()=>({refresh:{pause_when_unfocused:true},updated_at:10000,run:{since:1,requests:0,success:0,errors:0,canceled:0},policy:{enabled:true,retry_interval_seconds:3,switch_after_429:3},active:[],history:[]})};
  }
 });
 vm.runInContext(fs.readFileSync(path.join(assets,'public-status.js'),'utf8'),ctx);
 await settle();await settle();

 for(const id of ['personalHeadActions','personalRefreshBtn','personalQueryBtn','personalDraftBtn','personalClearBtn']){
  assert.equal(get(id).hidden,false,id+' must stay visible on mobile without local drafts');
 }

 // Draft button shows helpful warning when empty
 for(const fn of get('personalDraftBtn').events.click||[])await fn();
 assert.ok(get('personalMessage').className.includes('warning'));
 assert.ok(get('personalMessage').textContent.includes('未检测到已保存的代理配置'));
 assert.equal(personalRequests.length,0);

 // Refresh button with empty input guides user instead of issuing empty request
 for(const fn of get('personalRefreshBtn').events.click||[])await fn();
 assert.ok(get('personalMessage').className.includes('warning'));
 assert.ok(get('personalMessage').textContent.includes('请先输入 Project ID 或昵称'));
 assert.equal(personalRequests.length,0);

 // Typing query and clicking Refresh works directly and keeps head actions visible even when found=false
 get('personalQueryInput').value='proj-mobile';
 for(const fn of get('personalRefreshBtn').events.click||[])await fn();
 await settle();await settle();
 assert.equal(personalRequests.length,1);
 assert.deepEqual(Array.from(personalRequests[0].queries),['proj-mobile']);
 assert.equal(get('personalHeadActions').hidden,false);
 assert.equal(get('personalClearBtn').hidden,false);

 // CSS responsive, narrow viewport & strengthened leaderboard bars
 assert.ok(statusCss.includes('[hidden] {\n  display: none;\n}'));
 assert.ok(statusCss.includes('min-height: 100dvh;'));
 assert.ok(statusCss.includes('overflow: visible;\n  border-radius: 0;'));
 assert.ok(statusCss.includes('.personal-updated:empty {\n  display: none;\n}'));
 assert.ok(statusCss.includes('.pagination-btns {\n  display: inline-flex;\n  align-items: center;\n  flex-wrap: wrap;'));
 assert.ok(statusCss.includes('@media (max-width: 960px)'));
 assert.ok(statusCss.includes('@media (max-width: 560px)'));
 assert.ok(statusCss.includes('@media (max-width: 380px)'));
 assert.ok(statusCss.includes('.lb-main {\n    display: contents;\n  }'));
 assert.ok(statusCss.includes('@media (pointer: coarse)'));
 assert.ok(statusCss.includes('min-block-size: 38px;'));
 assert.ok(statusCss.includes('min-block-size: 40px;'));
 assert.ok(statusCss.includes('@media (forced-colors: active)'));
 assert.ok(statusCss.includes('--lb-bar-edge:'));
 assert.ok(statusCss.includes('rgba(var(--gold-rgb), .24)'));
 assert.ok(statusCss.includes('rgba(var(--gold-rgb), .27)'));
 assert.ok(statusCss.includes('rgba(212, 118, 112, .28)'));
 {
  const idx=statusCss.indexOf('.lb-row::before {');
  const block=statusCss.slice(idx,statusCss.indexOf('}',idx));
  assert.ok(!block.includes('border-right:'),'.lb-row::before should not draw a hard 2px border-right bar');
  assert.ok(!block.includes('transparent 100%'),'.lb-row::before should keep a crisp readable end instead of fading to transparent');
  assert.ok(block.includes('right center / 1px 100% no-repeat'),'.lb-row::before should render a 1px vertical hairline sheen at the bar end');
  assert.ok(statusCss.includes('.lb-row[style*="--lb-pct:100%"]::before'),'.lb-row 100% full bar should omit duplicate right hairline');
 }
});

test('load card renders 72h UTC+8 hourly success strip with exact thresholds, guides, scrub readout, muted palette, minimal copy and single-row mobile layout',async()=>{
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 const statusHtml=fs.readFileSync(path.join(assets,'public-status.html'),'utf8').replace(/\r\n/g,'\n');
 const statusCss=fs.readFileSync(path.join(assets,'public-status.css'),'utf8').replace(/\r\n/g,'\n');

 // Placed in the lower half of the load card right below #load
 const loadCard=statusHtml.slice(statusHtml.indexOf('hero-load-card'),statusHtml.indexOf('</section>',statusHtml.indexOf('hero-load-card')));
 assert.ok(loadCard.includes('id="load"') && loadCard.includes('id="loadHourly"'));
 assert.ok(loadCard.indexOf('id="loadHourly"')>loadCard.indexOf('id="load"'));

 // Single-row 72-column grid on desktop and mobile (never wraps into 3 rows) + taller plot + 75%/60% guides + calibrated 48h/24h anchors + muted palette
 assert.ok(statusCss.includes('grid-template-columns: repeat(72, minmax(0, 1fr));'));
 assert.ok(!statusCss.includes('repeat(24,'));
 assert.ok(statusCss.includes('--hourly-plot-h: 112px;') && statusCss.includes('--hourly-plot-h: 86px;'));
 assert.ok(!statusCss.includes('height: 68px;') && !statusCss.includes('height: 54px;'));
 assert.ok(statusCss.includes('.load-hourly-axis .axis-48h') && statusCss.includes('(23.5 / 72) * 100%'));
 assert.ok(statusCss.includes('.load-hourly-axis .axis-24h') && statusCss.includes('(47.5 / 72) * 100%'));
 assert.ok(statusCss.includes('.guide-75') && statusCss.includes('.guide-60'));
 assert.ok(statusCss.includes('touch-action: pan-y;'));
 assert.ok(!statusCss.includes('#7be6aa') && !statusCss.includes('#ff968b'));

 const h=harness();await settle();await settle();
 // Hidden when hourly_success_72h is absent
 assert.equal(h.get('loadHourly').hidden,true);

 // Anchor at 2026-12-08 16:00:00 UTC => 2026-12-09 00:00 (UTC+8)
 const curHour=Date.UTC(2026,11,8,16,0,0)/1000;
 const startHour=curHour-71*3600;
 const buckets=Array.from({length:72},(_,i)=>({hour:startHour+i*3600,requests:0,success:0,canceled:0}));
 // Bucket 0: 75.00% exact -> green (high)
 buckets[0]={hour:startHour,requests:4,success:3,canceled:0};
 // Bucket 1: 74.99% -> yellow (mid)
 buckets[1]={hour:startHour+3600,requests:10000,success:7499,canceled:0};
 // Bucket 2: 60.00% exact with canceled in denominator -> yellow (mid)
 buckets[2]={hour:startHour+2*3600,requests:10,success:6,canceled:2};
 // Bucket 3: 59.99% -> red (low)
 buckets[3]={hour:startHour+3*3600,requests:10000,success:5999,canceled:0};
 // Bucket 4: 0% with requests > 0 -> red (low) with linear 0% + is-zero marker
 buckets[4]={hour:startHour+4*3600,requests:2,success:0,canceled:1};
 // Bucket 71 (current UTC+8 00:00): 100% -> green (high)
 buckets[71]={hour:curHour,requests:5,success:5,canceled:0};

 h.setData({hourly_success_72h:{timezone:'UTC+8',hours:72,buckets}});
 await h.tick(5);

 assert.equal(h.get('loadHourly').hidden,false);
 const out=h.get('loadHourly').innerHTML;
 // Updated title with UTC+8 and include-canceled scope label, while keeping concise copy
 assert.ok(out.includes('<strong>近72小时每小时成功率（含取消） · UTC+8</strong>'));
 for(const removed of ['每格 1 小时','总成功率','成功 13','/ 共 ','(5/5)','title=']){
  assert.ok(!out.includes(removed),'unexpected verbose text: '+removed);
 }
 // Floating readout lives inside .load-hourly-plot directly above bars and starts hidden
 const plotPos=out.indexOf('class="load-hourly-plot"'),readoutPos=out.indexOf('id="loadHourlyReadout"'),barsPos=out.indexOf('class="load-hourly-bars"');
 assert.ok(plotPos>0 && readoutPos>plotPos && barsPos>readoutPos);
 assert.ok(out.includes('id="loadHourlyReadout" class="load-hourly-readout" aria-live="polite" hidden>'));
 // 72 slots rendered, read-only (no clickable buttons), with 75% and 60% guide marks
 assert.equal((out.match(/class="load-hourly-slot/g)||[]).length,72);
 assert.ok(!out.includes('<button'));
 assert.ok(out.includes('yaxis-75">75%') && out.includes('yaxis-60">60%'));
 assert.ok(out.includes('guide-75') && out.includes('guide-60'));
 // Threshold classes match: 2 high (bucket 0 & 71), 2 mid (bucket 1 & 2), 2 low (bucket 3 & 4)
 assert.equal((out.match(/load-hourly-fill tone-high/g)||[]).length,2);
 assert.equal((out.match(/load-hourly-fill tone-mid/g)||[]).length,2);
 assert.equal((out.match(/load-hourly-fill tone-low/g)||[]).length,2);
 // Linear bar height aligns with guides; 0% gets explicit is-zero class
 assert.ok(out.includes('tone-high" style="--bar-h:75%"'));
 assert.ok(out.includes('tone-low is-zero" style="--bar-h:0%"'));
 // Current hour rate sits in top-right header (after title, before chart/plot), without raw counts; 48h/24h axis labels carry calibrated classes
 const headPos=out.indexOf('load-hourly-head'),titlePos=out.indexOf('<strong>近72小时每小时成功率（含取消） · UTC+8</strong>'),curPos=out.indexOf('class="load-hourly-current"'),chartPos=out.indexOf('load-hourly-chart'),axisPos=out.indexOf('load-hourly-axis'),footPos=out.indexOf('load-hourly-foot');
 assert.ok(headPos>=0 && titlePos>headPos && curPos>titlePos && chartPos>curPos && axisPos>chartPos && footPos>axisPos);
 assert.ok(out.includes('当前小时成功率 <b class="hourly-val tone-high">100.00%</b>'));
 assert.ok(out.includes('<span class="axis-mid axis-48h">48h 前</span><span class="axis-mid axis-24h">24h 前</span>'));
 // UTC+8 cross-day axis labels (UTC 16:00 => UTC+8 00:00) without UTC+8 suffix
 assert.ok(out.includes('当前 00:00'));
 assert.ok(out.includes('12/06 01:00'));

 // Hover/scrub positions floating readout above active bar and keeps last value after leave/release
 const loadHourlyEl=h.get('loadHourly');
 const readoutEl=h.get('loadHourlyReadout');
 const readoutProps={};
 readoutEl.style={setProperty:(k,v)=>readoutProps[k]=v};
 readoutEl.offsetWidth=140;
 loadHourlyEl.getBoundingClientRect=()=>({left:-36,right:735,width:771});
 loadHourlyEl.querySelector=sel=>sel==='.load-hourly-bars'||sel==='.load-hourly-plot'?{getBoundingClientRect:()=>({left:0,width:720})}:null;
 loadHourlyEl.querySelectorAll=sel=>sel==='.load-hourly-slot'?Array.from({length:72},(_,i)=>({getBoundingClientRect:()=>({left:i*10,width:7})})):[];
 loadHourlyEl.events.pointermove({
  pointerType:'mouse',
  clientX:25,
  target:{closest:sel=>sel==='.load-hourly-plot'?{}:sel==='[data-hourly-idx]'?{dataset:{hourlyIdx:'2'}}:null}
 });
 assert.equal(readoutEl.hidden,false);
 assert.ok(readoutEl.innerHTML.includes('12/06 03:00–04:00'));
 assert.ok(readoutEl.innerHTML.includes('60.00%'));
 assert.ok(!readoutEl.innerHTML.includes('/10'));
 assert.ok(readoutProps['--readout-left'] && readoutProps['--readout-arrow']);
 // Moving mouse outside plot does not clear the last shown readout
 loadHourlyEl.events.pointermove({
  pointerType:'mouse',
  clientX:25,
  target:{closest:()=>null}
 });
 assert.equal(loadHourlyEl.events.pointerleave,undefined);
 assert.ok(readoutEl.innerHTML.includes('60.00%'));
 // Touch scrub by clientX onto an empty bucket (bucket 10), then lifting finger keeps the last readout
 loadHourlyEl.events.pointerdown({
  pointerType:'touch',
  clientX:105,
  target:{closest:sel=>sel==='.load-hourly-plot'?{}:null}
 });
 assert.ok(readoutEl.innerHTML.includes('无请求'));
 assert.equal(readoutProps['--readout-left'],'33.5px');
 assert.equal(readoutProps['--readout-arrow'],'70.0px');
 loadHourlyEl.events.pointerup({});
 assert.equal(readoutEl.hidden,false);
 assert.ok(readoutEl.innerHTML.includes('无请求'));

 // No redundant DOM rewrite when hourly buckets are unchanged
 const writes=h.get('loadHourly').writes;
 await h.tick(5);
 assert.equal(h.get('loadHourly').writes,writes);

 // Subsequent data refresh preserves last hovered bucket and its readout
 const shifted=buckets.slice(1).concat([{hour:curHour+3600,requests:4,success:4,canceled:0}]);
 h.setData({hourly_success_72h:{timezone:'UTC+8',hours:72,buckets:shifted}});
 await h.tick(5);
 assert.ok(h.get('loadHourly').innerHTML.includes('data-hourly-idx="9"'));
 assert.ok(h.get('loadHourly').innerHTML.includes('class="load-hourly-slot is-active" data-hourly-idx="9"'));
 assert.ok(h.get('loadHourly').innerHTML.includes('无请求'));
});

test('server-precomputed theme skips redundant first-load canvas extraction and still updates on background changes',()=>{
 const asset=name=>fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/',name),'utf8');
 const style={};
 const ctx=vm.createContext({currentAppearanceSettings:{font_color_type:'adaptive'},document:{documentElement:{style:{setProperty:(k,v)=>style[k]=v}}}});
 vm.runInContext(asset('appearance-theme.js'),ctx);
 ctx.extractAndSetColors({getImageData:()=>({data:new Uint8ClampedArray([0,47,167,255])})});
 assert.equal(style['--gold'],'#336cff');
 assert.equal(style['--text-custom'],'#f6f1e9');

 const computed=props=>({getPropertyValue:k=>props[k]||''});
 const ctx2=vm.createContext({
  window:{getComputedStyle:()=>computed({'--server-theme':'1','--bg-img':"url('/status/background.jpg?v=abc')"})},
  document:{documentElement:{}}
 });
 vm.runInContext(asset('appearance-theme.js'),ctx2);
 assert.equal(ctx2.matchesServerTheme('url("/status/background.jpg?v=abc")'),true);
 assert.equal(ctx2.matchesServerTheme("url('/status/background.jpg?v=def')"),false);
 assert.equal(ctx2.matchesServerTheme('#002fa7'),false);

 const ctx3=vm.createContext({
  window:{getComputedStyle:()=>computed({'--bg-img':"url('/status/background')"})},
  document:{documentElement:{}}
 });
 vm.runInContext(asset('appearance-theme.js'),ctx3);
 assert.equal(ctx3.matchesServerTheme("url('/status/background')"),false);
});

test('public status hides credentials nav link and personal card according to features flags',async()=>{
 const h=harness();await settle();await settle();
 h.setData({features:{credentials_page:false,personal_stats:false}});
 await h.tick(5);
 assert.equal(h.get('navCredentialsLink').hidden,true);
 assert.equal(h.get('personalCard').hidden,true);
 h.setData({features:{credentials_page:true,personal_stats:true}});
 await h.tick(5);
 assert.equal(h.get('navCredentialsLink').hidden,false);
 assert.equal(h.get('personalCard').hidden,false);
});

test('shared default public notice uses dynamic origin without hardcoded legacy IP',()=>{
 const asset=name=>fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/',name),'utf8');
 for(const f of ['appearance-theme.js','credential-theme.js','public-status.js']){
  assert.ok(!asset(f).includes('198.51' + '.100.10'),f+' must not hardcode legacy IP');
  assert.ok(!asset(f).includes('无头V'),f+' must not keep obsolete legacy copy');
  assert.ok(asset(f).includes('Gemini Platform Proxy 在线代理服务'),f+' must use Gemini Platform Proxy notice copy');
 }
 const ctx=vm.createContext({window:{location:{origin:'https://gpp.example.test'}}});
 vm.runInContext(asset('appearance-theme.js'),ctx);
 const notice=ctx.getDefaultPublicNotice();
 assert.ok(notice.includes('https://gpp.example.test/status'));
 assert.ok(notice.includes('https://gpp.example.test/credentials'));
 assert.ok(notice.includes('https://gpp.example.test/express/yes/medium'));
 const custom=ctx.getDefaultPublicNotice('https://custom.example.org/');
 assert.ok(custom.includes('https://custom.example.org/status'));
 assert.ok(!custom.includes('//status'));

 // credential-theme.js works both with shared getDefaultPublicNotice and standalone fallback
 const makeCredEls=()=>({
  publicAppearance:{textContent:JSON.stringify({background_image:'none',font_size:'14px'})},
  noticeModal:{className:'',hidden:false,addEventListener(){}},
  noticeModalBody:{textContent:''},
  noticeDontShowAgain:{checked:false,addEventListener(){}},
 });
 const elsWithShared=makeCredEls();
 const credCtx1=vm.createContext({
  window:{location:{origin:'https://shared.example.test'},localStorage:{getItem:()=>null,setItem(){},removeItem(){}}},
  document:{documentElement:{style:{setProperty(){}}},getElementById:id=>elsWithShared[id]||null,querySelectorAll:()=>[],addEventListener(){}},
 });
 vm.runInContext(asset('appearance-theme.js'),credCtx1);
 vm.runInContext(asset('credential-theme.js'),credCtx1);
 assert.ok(elsWithShared.noticeModalBody.textContent.includes('https://shared.example.test/credentials'));

 const elsStandalone=makeCredEls();
 const standaloneStyle={};
 const credCtx2=vm.createContext({
  window:{location:{origin:'https://standalone.example.test'},localStorage:{getItem:()=>null,setItem(){},removeItem(){}}},
  document:{documentElement:{style:{setProperty:(k,v)=>{standaloneStyle[k]=v;}}},getElementById:id=>elsStandalone[id]||null,querySelectorAll:()=>[],addEventListener(){}},
 });
 vm.runInContext(asset('credential-theme.js'),credCtx2);
 assert.ok(elsStandalone.noticeModalBody.textContent.includes('https://standalone.example.test/credentials'));
 assert.ok(!elsStandalone.noticeModalBody.textContent.includes('198.51' + '.100.10'));
 assert.equal(standaloneStyle['--veil-alpha'],'0.67');
 assert.equal(standaloneStyle['--card-alpha'],'0.67');
 assert.equal(standaloneStyle['--glass-blur'],'0px');
 assert.equal(standaloneStyle['--radius'],'16px');
});

test('public appearance sliders sync CSS variables cleanly and public CSS files contain zero !important',async()=>{
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 const statusCss=fs.readFileSync(path.join(assets,'public-status.css'),'utf8');
 const credCss=fs.readFileSync(path.join(assets,'credential-builder.css'),'utf8');
 assert.equal((statusCss.match(/!important/gi)||[]).length,0,'public-status.css must contain zero !important');
 assert.equal((credCss.match(/!important/gi)||[]).length,0,'credential-builder.css must contain zero !important');
 assert.ok(statusCss.includes('var(--veil-alpha, 0.38)'));
 assert.ok(statusCss.includes('var(--card-alpha, 0.46)'));
 assert.ok(statusCss.includes('var(--glass-blur, 14px)'));
 assert.ok(credCss.includes('var(--card-alpha, 0.46)'));

 // Verify public-status.js syncs optional slider fields onto :root style
 const statusStyle={};
 const els=new Map();
 const get=id=>{if(!els.has(id))els.set(id,{id,value:'',textContent:'',className:'',hidden:false,disabled:false,attrs:{},events:{},addEventListener(n,f){this.events[n]=f;},setAttribute(k,v){this.attrs[k]=v;}});return els.get(id);};
 const statusCtx=vm.createContext({
  document:{
   hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],addEventListener(){},
   documentElement:{style:{setProperty:(k,v)=>{statusStyle[k]=v;}}}
  },
  window:{location:{origin:'https://status.example.test'},addEventListener(){}},
  Date:Object.assign(function(...a){return new Date(...(a.length?a:[10000]));},{now:()=>10000}),
  AbortController,
  setTimeout:()=>1,
  clearTimeout(){},
  fetch:async()=>({
   ok:true,status:200,
   json:async()=>({
    refresh:{pause_when_unfocused:true},updated_at:10000,
    appearance:{font_size:'15px',background_image:'none',veil_opacity:45,card_opacity:72,glass_blur:20,bg_brightness:90,bg_saturate:125,bg_blur:8,card_radius:24,bg_size:'contain',bg_position_x:'left',bg_position:'top'},
    run:{since:1,requests:1,success:1,errors:0,canceled:0},
    policy:{enabled:true,retry_interval_seconds:3,switch_after_429:3},
    active:[],history:[]
   })
  })
 });
 vm.runInContext(fs.readFileSync(path.join(assets,'public-status.js'),'utf8'),statusCtx);
 await settle();await settle();
 assert.equal(statusStyle['--veil-alpha'],'0.45');
 assert.equal(statusStyle['--card-alpha'],'0.72');
 assert.equal(statusStyle['--glass-blur'],'20px');
 assert.equal(statusStyle['--bg-brightness'],'0.9');
 assert.equal(statusStyle['--bg-saturate'],'1.25');
 assert.equal(statusStyle['--bg-blur'],'8px');
 assert.equal(statusStyle['--bg-scale'],'1.0300');
 assert.equal(statusStyle['--radius'],'24px');
 assert.equal(statusStyle['--bg-size'],'contain');
 assert.equal(statusStyle['--bg-pos-x'],'left');
 assert.equal(statusStyle['--bg-pos-y'],'top');
 assert.equal(statusStyle['--bg-pos'],'left top');
 assert.ok(!get('noticeModalBody').innerHTML.includes('PVP'));

 // Verify credential-theme.js syncs optional slider fields onto :root style
 const credStyle={};
 const credEls={
  publicAppearance:{textContent:JSON.stringify({background_image:'none',font_size:'14px',veil_opacity:0,card_opacity:85,glass_blur:12,bg_brightness:115,bg_saturate:80,bg_blur:0,card_radius:14,bg_zoom:140,bg_offset_x:-10,bg_offset_y:15,bg_size:'cover',bg_position_x:'right',bg_position:'bottom'})},
  noticeModal:{className:'',hidden:false,addEventListener(){}},
  noticeModalBody:{textContent:''},
  noticeDontShowAgain:{checked:false,addEventListener(){}},
 };
 const credCtx=vm.createContext({
  window:{location:{origin:'https://cred.example.test'},localStorage:{getItem:()=>null,setItem(){},removeItem(){}}},
  document:{documentElement:{style:{setProperty:(k,v)=>{credStyle[k]=v;}}},getElementById:id=>credEls[id]||null,querySelectorAll:()=>[],addEventListener(){}},
 });
 vm.runInContext(fs.readFileSync(path.join(assets,'credential-theme.js'),'utf8'),credCtx);
 assert.equal(credStyle['--veil-alpha'],'0');
 assert.equal(credStyle['--card-alpha'],'0.85');
 assert.equal(credStyle['--glass-blur'],'12px');
 assert.equal(credStyle['--bg-brightness'],'1.15');
 assert.equal(credStyle['--bg-saturate'],'0.8');
 assert.equal(credStyle['--bg-blur'],'0px');
 assert.equal(credStyle['--bg-zoom'],'1.4');
 assert.equal(credStyle['--bg-offset-x'],'-10%');
 assert.equal(credStyle['--bg-offset-y'],'15%');
 assert.equal(credStyle['--bg-scale'],'1.4000');
 assert.equal(credStyle['--radius'],'14px');
 assert.equal(credStyle['--bg-size'],'cover');
 assert.equal(credStyle['--bg-pos-x'],'right');
 assert.equal(credStyle['--bg-pos-y'],'bottom');
 assert.equal(credStyle['--bg-pos'],'right bottom');
 assert.ok(!credEls.noticeModalBody.textContent.includes('PVP'));

 // Verify /status notice modal auto-popup & gpp_status_notice_hide persistence
 const statusHtml=fs.readFileSync(path.join(assets,'public-status.html'),'utf8');
 assert.ok(statusHtml.includes('<div id="noticeModal" class="notice-modal-backdrop hidden" hidden role="dialog" aria-modal="true" aria-labelledby="noticeModalTitle">'),'public-status.html #noticeModal must start hidden in static HTML to prevent first-frame FOUC');
 assert.ok(statusHtml.includes('id="noticeDontShowAgain"'));
 assert.ok(statusHtml.includes('下次不再显示'));
 const noticeStore=new Map();
 const makeNoticeStatusRun=()=>{
  const mEls=new Map();
  const getEl=id=>{
   if(!mEls.has(id)){
     let isHidden=id==='noticeModal';
     let cls=id==='noticeModal'?'notice-modal-backdrop hidden':'';
     const el={
      id,value:'',checked:false,textContent:'',disabled:false,attrs:id==='noticeModal'?{hidden:''}:{},events:{},
      hiddenMutations:0,classMutations:0,
      get hidden(){return isHidden;},
      set hidden(v){isHidden=Boolean(v);this.hiddenMutations++;},
      get className(){return cls;},
      set className(v){cls=String(v);this.classMutations++;},
      classList:{remove(){},add(){}},
      addEventListener(n,f){this.events[n]=f;},
      setAttribute(k,v){this.attrs[k]=v;},
      removeAttribute(k){delete this.attrs[k];},
      set innerHTML(v){this.html=v;},
      get innerHTML(){return this.html||'';}
     };
     mEls.set(id,el);
   }
   return mEls.get(id);
  };
  const c=vm.createContext({
   document:{hasFocus:()=>true,hidden:false,getElementById:getEl,querySelectorAll:()=>[],addEventListener(){}},
   window:{location:{origin:'https://status.example.test'},localStorage:{getItem:k=>noticeStore.get(k)??null,setItem:(k,v)=>noticeStore.set(k,String(v)),removeItem:k=>noticeStore.delete(k)},addEventListener(){}},
   Date:Object.assign(function(...a){return new Date(...(a.length?a:[10000]));},{now:()=>10000}),
   AbortController,setTimeout:()=>1,clearTimeout(){},
   fetch:async()=>({ok:true,status:200,json:async()=>({refresh:{pause_when_unfocused:true},updated_at:10000,run:{since:1,requests:0,success:0,errors:0,canceled:0},policy:{enabled:true,retry_interval_seconds:3,switch_after_429:3},active:[],history:[]})})
  });
  vm.runInContext(fs.readFileSync(path.join(assets,'public-status.js'),'utf8'),c);
  return {getEl};
 };
 const run1=makeNoticeStatusRun();
 assert.equal(run1.getEl('noticeModal').hidden,false,'first visit must auto-open #noticeModal');
 assert.equal(run1.getEl('noticeModal').className,'notice-modal-backdrop');
 assert.equal('hidden' in run1.getEl('noticeModal').attrs,false);
 run1.getEl('noticeDontShowAgain').checked=true;
 run1.getEl('closeNoticeBtn').events.click();
 assert.equal(run1.getEl('noticeModal').hidden,true);
 assert.equal(run1.getEl('noticeModal').className,'notice-modal-backdrop hidden');
 assert.equal(noticeStore.get('gpp_status_notice_hide'),'1');

 const run2=makeNoticeStatusRun();
 assert.equal(run2.getEl('noticeModal').hidden,true,'subsequent visit must stay hidden when gpp_status_notice_hide=1');
 assert.equal(run2.getEl('noticeModal').className,'notice-modal-backdrop hidden');
 assert.equal(run2.getEl('noticeModal').hiddenMutations,0,'dismissed #noticeModal must keep initial hidden untouched with zero DOM mutations');
 assert.equal(run2.getEl('noticeModal').classMutations,0,'dismissed #noticeModal must keep initial hidden class untouched');
 assert.equal(run2.getEl('noticeDontShowAgain').checked,true);
 run2.getEl('openNoticeBtn').events.click();
 assert.equal(run2.getEl('noticeModal').hidden,false,'manual 📰 查看公告 button still opens modal anytime');
 assert.equal(run2.getEl('noticeModal').className,'notice-modal-backdrop');
});

test('load card third metric switches between available_nodes (proxy) and 服务器直连 (direct), and 16 new optional columns render in table & detail dialog',async()=>{
 const h=harness();await settle();await settle();
 // Default proxy mode shows 可用节点
 assert.match(h.get('load').innerHTML,/<span>可用节点<\/span><strong[^>]*>10<\/strong>/);
 assert.ok(!h.get('load').innerHTML.includes('服务器直连'));

 // Top-level outbound_mode: 'direct' displays ['出站模式', '服务器直连']
 h.setData({outbound_mode:'direct',available_nodes:0});
 await h.tick(5);
 assert.match(h.get('load').innerHTML,/<span>出站模式<\/span><strong[^>]*>服务器直连<\/strong>/);
 assert.ok(!h.get('load').innerHTML.includes('可用节点'));

 // Fallback via policy.outbound_mode: 'direct' also displays ['出站模式', '服务器直连']
 h.setData({outbound_mode:undefined,policy:{enabled:true,outbound_mode:'direct',retry_interval_seconds:3,switch_after_429:8}});
 await h.tick(5);
 assert.match(h.get('load').innerHTML,/<span>出站模式<\/span><strong[^>]*>服务器直连<\/strong>/);

 // Switching back to proxy restores 可用节点
 h.setData({outbound_mode:'proxy',available_nodes:18,policy:{enabled:true,outbound_mode:'proxy',retry_interval_seconds:3,switch_after_429:8}});
 await h.tick(5);
 assert.match(h.get('load').innerHTML,/<span>可用节点<\/span><strong[^>]*>18<\/strong>/);

 // Verify all 16 newly added optional columns in active/history tables, live in-place tick for brewing_ms & retry_wait_ms, and row detail dialog
 const els=new Map(),copied=[],liveAgeCells=[];
 const get=id=>{
  if(!els.has(id)){
   els.set(id,{
    id,value:'',textContent:'',className:'',hidden:false,disabled:false,open:false,writes:0,attrs:{},events:{},
    addEventListener(n,f){(this.events[n]=this.events[n]||[]).push(f);},
    setAttribute(k,v){this.attrs[k]=v;},
    showModal(){this.open=true;},
    close(){this.open=false;},
    set innerHTML(v){this.html=v;this.writes++;},
    get innerHTML(){return this.html||'';}
   });
  }
  return els.get(id);
 };
 const activeCols=[
  {id:'family',label:'模型家族',kind:'text'},
  {id:'api_protocol',label:'接入协议',kind:'text'},
  {id:'priority_headers',label:'优先路由头',kind:'boolean'},
  {id:'search_grounding',label:'联网搜索',kind:'boolean'},
  {id:'thought_keepalive',label:'思考保活剥离',kind:'boolean'},
  {id:'signature_fallback',label:'缺签自动补齐',kind:'boolean'},
  {id:'queue_timeout_sec',label:'生效排队超时',kind:'text'},
  {id:'express_location',label:'命中地区',kind:'text'},
  {id:'credential_count',label:'轮询 Key 组数',kind:'number'},
  {id:'outbound_mode',label:'出站方式',kind:'text'},
  {id:'node_protocol',label:'节点协议',kind:'text'},
  {id:'brewing_ms',label:'思考酝酿耗时',kind:'duration'},
  {id:'retry_wait_ms',label:'重试等待耗时',kind:'duration'},
  {id:'cache_hit_rate',label:'缓存命中率',kind:'text'},
  {id:'uncached_prompt_tokens',label:'未缓存输入 Token',kind:'number'},
  {id:'thought_ratio',label:'思考 Token 占比',kind:'text'},
 ];
 const historyCols=[
  {id:'started_at',label:'发起时间',kind:'time'},
  ...activeCols.slice(1),
 ];
 let curBrewingMs=1250,curRetryWaitMs=600;
 let nextTimer=0,clock=10000;const timers=new Map();
 const ctx=vm.createContext({
  document:{
   hasFocus:()=>true,hidden:false,getElementById:get,
   querySelectorAll:sel=>sel==='[data-active-age]'?liveAgeCells:[],
   addEventListener(){}
  },
  window:{getSelection:()=>'',addEventListener(){}},
  navigator:{clipboard:{writeText:async t=>copied.push(t)}},
  Date:Object.assign(function(...a){return new Date(...(a.length?a:[clock]));},{now:()=>clock}),
  AbortController,
  setTimeout:(fn,d)=>{timers.set(++nextTimer,{fn,at:clock+d});return nextTimer;},
  clearTimeout:id=>timers.delete(id),
  fetch:async url=>({
   ok:true,status:200,
   json:async()=>({
    refresh:{pause_when_unfocused:true},updated_at:clock,history_available:true,
    outbound_mode:'direct',
    run:{since:1,requests:2,success:2,errors:0,canceled:0},
    run_today:{since:1,requests:2,success:2,errors:0,canceled:0},
    policy:{enabled:true,outbound_mode:'direct',retry_interval_seconds:3,switch_after_429:8},
    active_columns:activeCols,
    active:[{
     family:'text',api_protocol:'Gemini',priority_headers:true,search_grounding:false,
     thought_keepalive:true,signature_fallback:true,queue_timeout_sec:'90 秒',
     express_location:'global',credential_count:3,outbound_mode:'直连',node_protocol:'direct',
     brewing_ms:curBrewingMs,retry_wait_ms:curRetryWaitMs,
     cache_hit_rate:'42.5%',uncached_prompt_tokens:12800,thought_ratio:'61.8%',
    }],
    history_columns:historyCols,
    history:[
     {
      started_at:1765881600,api_protocol:'OpenAI',priority_headers:false,search_grounding:true,
      thought_keepalive:false,signature_fallback:true,queue_timeout_sec:'不限',
      express_location:'us-central1',credential_count:2,outbound_mode:'代理池',node_protocol:'vless',
      brewing_ms:3450,retry_wait_ms:null,
      cache_hit_rate:'75.0%',uncached_prompt_tokens:4200,thought_ratio:'38.4%',
     },
     {
      started_at:0,api_protocol:'Gemini',priority_headers:true,search_grounding:false,
      thought_keepalive:true,signature_fallback:false,queue_timeout_sec:'-',
      express_location:'global',credential_count:1,outbound_mode:'direct',node_protocol:'direct',
      brewing_ms:null,retry_wait_ms:0,
      cache_hit_rate:'-',uncached_prompt_tokens:500,thought_ratio:'-',
     },
    ],
   })
  })
 });
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.js'),'utf8'),ctx);
 await settle();await settle();

 const activeHtml=get('active').innerHTML;
 assert.ok(activeHtml.includes('<span class="bool-badge is-yes">是</span>'));
 assert.ok(activeHtml.includes('<span class="bool-badge is-no">否</span>'));
 assert.ok(activeHtml.includes('data-live-field="brewing_ms"'));
 assert.ok(activeHtml.includes('data-live-field="retry_wait_ms"'));
 assert.ok(activeHtml.includes('1.25s'));
 assert.ok(activeHtml.includes('0.60s'));
 assert.ok(activeHtml.includes('12,800'));
 assert.ok(activeHtml.includes('42.5%'));
 assert.ok(activeHtml.includes('61.8%'));

 // Simulate 1s active tick: brewing_ms & retry_wait_ms update in place WITHOUT rebuilding table HTML
 const activeWritesBefore=get('active').writes;
 const brewCell={dataset:{activeAge:'0',liveField:'brewing_ms'},textContent:'1.25s',attrs:{},setAttribute(k,v){this.attrs[k]=v;}};
 const retryCell={dataset:{activeAge:'0',liveField:'retry_wait_ms'},textContent:'0.60s',attrs:{},setAttribute(k,v){this.attrs[k]=v;}};
 liveAgeCells.push(brewCell,retryCell);
 curBrewingMs=2250;curRetryWaitMs=1600;
 const [[tid,t]]=[...timers].sort((a,b)=>a[1].at-b[1].at);
 timers.delete(tid);clock=t.at;t.fn();
 await settle();await settle();
 assert.equal(get('active').writes,activeWritesBefore,'active table must update brewing_ms & retry_wait_ms in place without full table rewrite');
 assert.equal(brewCell.textContent,'2.25s');
 assert.equal(brewCell.attrs.title,'2.25s');
 assert.equal(retryCell.textContent,'1.60s');

 // Verify history table renders started_at <time>, zero/null safe dashes, and row detail modal copy
 const histHtml=get('history').innerHTML;
 assert.ok(histHtml.includes('<time class="cell-time">'));
 assert.ok(histHtml.includes('us-central1'));
 assert.ok(histHtml.includes('vless'));
 assert.ok(histHtml.includes('3.45s'));
 assert.ok(histHtml.includes('4,200'));

 const fakeHistTr={dataset:{detailTable:'history',detailIdx:'0'}};
 for(const fn of get('history').events.click||[]){
  fn({target:{closest:sel=>sel==='tr[data-detail-table]'?fakeHistTr:null}});
 }
 assert.equal(get('rowDetailModal').open,true);
 const detailHtml=get('rowDetailBody').innerHTML;
 assert.ok(detailHtml.includes('<dt>发起时间</dt>'));
 assert.ok(detailHtml.includes('<span class="bool-badge is-yes">是</span>'));
 assert.ok(detailHtml.includes('75.0%'));
 assert.ok(detailHtml.includes('3.45s'));
 for(const fn of get('copyRowDetailBtn').events.click||[])await fn();
 assert.equal(copied.length,1);
 assert.ok(copied[0].includes('联网搜索：是'));
 assert.ok(copied[0].includes('优先路由头：否'));
 assert.ok(copied[0].includes('缓存命中率：75.0%'));
});

test('Plan B delta polling merges active upserts/removed/order, advances local timers accurately, handles summary_unchanged, 304, paging reset and boot_id switch',async()=>{
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 const els=new Map(),timers=new Map(),liveAgeCells=[];
 let nextTimer=0,clock=100000;
 const reqLog=[];
 const get=id=>{
  if(!els.has(id)){
   els.set(id,{
    id,value:id==='historyLimit'?'20':'',textContent:'',className:'',hidden:false,disabled:false,writes:0,attrs:{},events:{},
    addEventListener(n,f){(this.events[n]=this.events[n]||[]).push(f);},
    setAttribute(k,v){this.attrs[k]=v;},
    set innerHTML(v){this.html=v;this.writes++;},
    get innerHTML(){return this.html||'';}
   });
  }
  return els.get(id);
 };
 const activeCols=[
  {id:'model',label:'模型',kind:'text'},
  {id:'state',label:'状态',kind:'text'},
  {id:'elapsed_ms',label:'总时间',kind:'duration'},
  {id:'current_wait_ms',label:'排队时间',kind:'waiting'},
  {id:'brewing_ms',label:'思考酝酿耗时',kind:'duration'},
  {id:'retry_wait_ms',label:'重试等待耗时',kind:'duration'},
  {id:'output_tokens',label:'输出Token',kind:'number'},
 ];
 const historyCols=[{id:'request_id',label:'请求ID',kind:'text'},{id:'result',label:'结果',kind:'text'}];
 let responder=null;
 class ClockDate extends Date{constructor(...a){super(...(a.length?a:[clock]));}static now(){return clock;}}
 const ctx=vm.createContext({
  document:{
   hasFocus:()=>true,hidden:false,getElementById:get,
   querySelectorAll:sel=>sel==='[data-active-age]'?liveAgeCells:[],
   addEventListener(){}
  },
  window:{addEventListener(){}},
  Date:ClockDate,
  AbortController,
  setTimeout:(fn,d)=>{timers.set(++nextTimer,{fn,at:clock+d});return nextTimer;},
  clearTimeout:id=>timers.delete(id),
  fetch:async(url,opts)=>{
   reqLog.push({url,cache:opts?.cache,headers:{...(opts?.headers||{})}});
   assert.equal(opts.credentials,'omit');
   assert.equal(opts.cache,'no-cache');
   return responder(url,opts);
  }
 });
 const tick=async(n=1)=>{
  for(let i=0;i<n;i++){
   const [id,item]=[...timers].sort((a,b)=>a[1].at-b[1].at)[0];
   timers.delete(id);
   clock=item.at;
   item.fn();
   await settle();await settle();
  }
 };
 const mkResp=(body,status=200,etag='')=>({
  ok:status>=200&&status<300,
  status,
  headers:{get:k=>k.toLowerCase()==='etag'?etag:null},
  json:async()=>body
 });

 // 1. 首次全量下发：包含 4 种状态行（不勾选 id 列，仅凭 _k 识别）与 boot_id / summary_rev / active_rev
 responder=()=>mkResp({
  boot_id:'bootaaaa11112222',summary_rev:10,active_rev:20,updated_at:100000,
  history_available:true,available_nodes:8,active_count:3,output_count:2,
  run:{since:1,requests:5,success:4,errors:1,canceled:0},
  run_today:{since:1,requests:5,success:4,errors:1,canceled:0},
  policy:{enabled:true,version:'v1',retry_interval_seconds:3,switch_after_429:4},
  leaderboard:{winners:[{username:'u1',success:4,most_used_model:'gemini-4-argon'}]},
  active_columns:activeCols,
  active:[
   {_k:'k_pvp',model:'m-pvp',state:'PVP中 (ง •̀_•́)ง',elapsed_ms:2000,current_wait_ms:500,brewing_ms:null,retry_wait_ms:300,output_tokens:0},
   {_k:'k_brew',model:'m-brew',state:'酝酿中 (･ω･?)',elapsed_ms:4000,current_wait_ms:null,brewing_ms:1000,retry_wait_ms:400,output_tokens:0},
   {_k:'k_out',model:'m-out',state:'输出中 (ﾉ>ω<)ﾉ',elapsed_ms:6000,current_wait_ms:200,brewing_ms:1500,retry_wait_ms:500,output_tokens:30},
   {_k:'k_done',model:'m-done',state:'成功结束 (๑•̀ㅂ•́)و',elapsed_ms:9000,current_wait_ms:null,brewing_ms:1200,retry_wait_ms:600,output_tokens:80},
  ],
  history_columns:historyCols,
  history:[{request_id:'h-p1',result:'成功'}],
  history_total:40,history_page:1,history_limit:20,
 },200,'W/"etag-full-1"');

 vm.runInContext(fs.readFileSync(path.join(assets,'public-status.js'),'utf8'),ctx);
 await settle();await settle();
 assert.equal(reqLog[0].url,'/status/data');
 assert.ok(get('active').innerHTML.includes('m-pvp'));
 assert.ok(get('history').innerHTML.includes('h-p1'));

 // 准备模拟 [data-active-age] 单元格，验证本地推进 1000ms 时不重建表格 DOM 且规则 100% 匹配后端
 const cells={};
 for(let rowIdx=0;rowIdx<4;rowIdx++){
  for(const field of ['elapsed_ms','current_wait_ms','brewing_ms','retry_wait_ms']){
   const c={dataset:{activeAge:String(rowIdx),liveField:field},textContent:'',attrs:{},setAttribute(k,v){this.attrs[k]=v;}};
   cells[`${rowIdx}:${field}`]=c;
   liveAgeCells.push(c);
  }
 }

 // 2. 第 2 秒 1s delta（空 upserts）：按 dt=1000 本地推进纯计时字段，retry_wait_ms 与已结束行冻结，输出中行不推进 current_wait_ms/brewing_ms
 const activeWritesBeforeTick=get('active').writes;
 responder=(url)=>{
  assert.equal(url,'/status/data?part=active&boot=bootaaaa11112222&arev=20');
  return mkResp({
   delta:true,boot_id:'bootaaaa11112222',active_rev:20,updated_at:101000,
   active_count:3,output_count:2,upserts:[],removed:[]
  },200,'W/"etag-act-20"');
 };
 await tick(1);
 assert.equal(get('active').writes,activeWritesBeforeTick,'clock-only delta must update cells in place without full table rewrite');
 // Row 0 (PVP中): elapsed 2->3s, current_wait 0.5->1.5s, brewing -, retry_wait 0.30s unchanged
 assert.equal(cells['0:elapsed_ms'].textContent,'3.00s');
 assert.equal(cells['0:current_wait_ms'].textContent,'1.50s');
 assert.equal(cells['0:brewing_ms'].textContent,'-');
 assert.equal(cells['0:retry_wait_ms'].textContent,'0.30s');
 // Row 1 (酝酿中): elapsed 4->5s, brewing 1->2s, retry_wait 0.40s unchanged
 assert.equal(cells['1:elapsed_ms'].textContent,'5.00s');
 assert.equal(cells['1:brewing_ms'].textContent,'2.00s');
 assert.equal(cells['1:retry_wait_ms'].textContent,'0.40s');
 // Row 2 (输出中): elapsed 6->7s, current_wait 0.20s unchanged, brewing 1.50s unchanged, retry_wait 0.50s unchanged
 assert.equal(cells['2:elapsed_ms'].textContent,'7.00s');
 assert.equal(cells['2:current_wait_ms'].textContent,'0.20s');
 assert.equal(cells['2:brewing_ms'].textContent,'1.50s');
 assert.equal(cells['2:retry_wait_ms'].textContent,'0.50s');
 // Row 3 (成功结束): 全部冻结不动
 assert.equal(cells['3:elapsed_ms'].textContent,'9.00s');
 assert.equal(cells['3:brewing_ms'].textContent,'1.20s');
 assert.equal(cells['3:retry_wait_ms'].textContent,'0.60s');

 // 3. 第 3 秒 1s delta 返回 304 Not Modified：验证携带 If-None-Match，不报错，更新时间显示，跳过重渲染
 const activeWritesBefore304=get('active').writes;
 responder=(url,opts)=>{
  assert.equal(url,'/status/data?part=active&boot=bootaaaa11112222&arev=20');
  assert.equal(opts.headers['If-None-Match'],'W/"etag-act-20"');
  return mkResp(null,304,'W/"etag-act-20"');
 };
 await tick(1);
 assert.equal(get('message').textContent,'');
 assert.ok(get('updated').textContent.startsWith('更新于 '));
 assert.equal(get('active').writes,activeWritesBefore304);

 // 4. 第 4 秒 1s delta：合并 upserts（校准 k_out + 新增 k_new）、移除 k_done、并按 order 重排
 responder=(url)=>{
  assert.equal(url,'/status/data?part=active&boot=bootaaaa11112222&arev=20');
  return mkResp({
   delta:true,boot_id:'bootaaaa11112222',active_rev:21,updated_at:103000,
   active_count:3,output_count:2,
   upserts:[
    {_k:'k_out',model:'m-out',state:'输出中 (ﾉ>ω<)ﾉ',elapsed_ms:9100,current_wait_ms:null,brewing_ms:1500,retry_wait_ms:500,output_tokens:99},
    {_k:'k_new',model:'m-new',state:'准备请求 (･ω･)ﾉ',elapsed_ms:100,current_wait_ms:100,brewing_ms:null,retry_wait_ms:null,output_tokens:0},
   ],
   removed:['k_done'],
   order:['k_new','k_out','k_pvp','k_brew']
  },200,'W/"etag-act-21"');
 };
 await tick(1);
 const htmlAfterDelta=get('active').innerHTML;
 assert.ok(htmlAfterDelta.includes('m-new'));
 assert.ok(!htmlAfterDelta.includes('m-done'));
 assert.ok(htmlAfterDelta.includes('99'));
 // k_out 使用服务端精确校准值 9.10s（而非再叠加 dt），k_pvp 从 3.00s + dt(2000ms) 推进到 5.00s
 assert.ok(htmlAfterDelta.includes('9.10s'));
 assert.ok(htmlAfterDelta.includes('5.00s'));
 assert.ok(htmlAfterDelta.indexOf('m-new')<htmlAfterDelta.indexOf('m-out'));
 assert.ok(htmlAfterDelta.indexOf('m-out')<htmlAfterDelta.indexOf('m-pvp'));

 // 5. 第 5 秒 active、第 6 秒 5s full 轮询：带 boot + srev + arev，命中 summary_unchanged=true 复用慢变块并刷新实时 run/available_nodes
 responder=()=>mkResp({delta:true,boot_id:'bootaaaa11112222',active_rev:21,updated_at:104000,active_count:3,output_count:2,upserts:[],removed:[]},200,'W/"etag-act-21b"');
 await tick(1);
 const histWritesBeforeSU=get('history').writes;
 responder=(url)=>{
  assert.equal(url,'/status/data?boot=bootaaaa11112222&srev=10&arev=21');
  return mkResp({
   summary_unchanged:true,delta:true,
   boot_id:'bootaaaa11112222',summary_rev:10,active_rev:21,updated_at:105000,
   run:{since:1,requests:9,success:8,errors:1,canceled:0},
   available_nodes:12,active_count:3,output_count:2,
   upserts:[],removed:[]
  },200,'W/"etag-su-1"');
 };
 await tick(1);
 assert.equal(get('history').writes,histWritesBeforeSU,'summary_unchanged must preserve cached history without redundant rewrite');
 assert.ok(get('history').innerHTML.includes('h-p1'));
 assert.ok(get('policy').innerHTML.includes('v1'));
 assert.ok(get('load').innerHTML.includes('12'));
 assert.ok(get('run').innerHTML.includes('9'));

 // 6. 翻页（点击下一页）必须重置 summaryRev=0（URL 不带 srev），立即拉取第 2 页完整数据
 responder=(url)=>{
  assert.equal(url,'/status/data?page=2&limit=20&boot=bootaaaa11112222&arev=21');
  return mkResp({
   boot_id:'bootaaaa11112222',summary_rev:11,active_rev:21,updated_at:105100,
   history_available:true,available_nodes:12,active_count:3,output_count:2,
   run:{since:1,requests:9,success:8,errors:1,canceled:0},
   run_today:{since:1,requests:9,success:8,errors:1,canceled:0},
   policy:{enabled:true,version:'v1',retry_interval_seconds:3,switch_after_429:4},
   delta:true,upserts:[],removed:[],
   history_columns:historyCols,
   history:[{request_id:'h-p2',result:'成功'}],
   history_total:40,history_page:2,history_limit:20,
  },200,'W/"etag-p2"');
 };
 get('historyNext').events.click[0]();
 await settle();await settle();
 assert.ok(get('history').innerHTML.includes('h-p2'));

 // 7. 暂停后手动恢复刷新也必须重置 summaryRev=0（不带 srev）
 get('pause').events.click[0]();
 responder=(url)=>{
  assert.ok(!url.includes('srev='),'manual resume must reset summaryRev=0 to fetch full target page');
  return mkResp({
   boot_id:'bootaaaa11112222',summary_rev:11,active_rev:21,updated_at:105200,
   history_available:true,available_nodes:12,active_count:3,output_count:2,
   run:{since:1,requests:9,success:8,errors:1,canceled:0},
   policy:{enabled:true,version:'v1',retry_interval_seconds:3,switch_after_429:4},
   delta:true,upserts:[],removed:[],
   history_columns:historyCols,
   history:[{request_id:'h-p2',result:'成功'}],
   history_total:40,history_page:2,history_limit:20,
  },200,'W/"etag-p2-resumed"');
 };
 get('pause').events.click[0]();
 await settle();await settle();

 // 8. 蓝绿切槽/重启导致 boot_id 变化：后端回退 full_active=true，前端清空旧行重建并切换新 boot_id，同时下一次立即拉全量同步新槽位
 responder=(url)=>{
  assert.ok(url.includes('boot=bootaaaa11112222'));
  return mkResp({
   full_active:true,boot_id:'bootbbbb99998888',active_rev:1,updated_at:106200,
   active_count:1,output_count:0,
   active_columns:activeCols,
   active:[{_k:'k_green',model:'m-green-slot',state:'PVP中 (ง •̀_•́)ง',elapsed_ms:500,current_wait_ms:500,brewing_ms:null,retry_wait_ms:null,output_tokens:0}],
   winners:[]
  },200,'W/"etag-green-1"');
 };
 await tick(1);
 assert.ok(get('active').innerHTML.includes('m-green-slot'));
 assert.ok(!get('active').innerHTML.includes('m-pvp'));
 assert.ok(!get('active').innerHTML.includes('m-new'));

 // 切槽后下一次轮询应自动转为全量拉取新槽位汇总，且携带新 boot_id 与新 arev=1（不携带旧 srev）
 responder=(url)=>{
  assert.equal(url,'/status/data?page=2&limit=20&boot=bootbbbb99998888&arev=1');
  return mkResp({
   boot_id:'bootbbbb99998888',summary_rev:1,active_rev:1,updated_at:107200,
   history_available:true,available_nodes:9,active_count:1,output_count:0,
   run:{since:1,requests:1,success:1,errors:0,canceled:0},
   policy:{enabled:true,version:'v2-green',retry_interval_seconds:3,switch_after_429:4},
   delta:true,upserts:[],removed:[],
   history_columns:historyCols,
   history:[{request_id:'h-green',result:'成功'}],
   history_total:1,history_page:1,history_limit:20,
  },200,'W/"etag-green-full"');
 };
 await tick(1);
 assert.ok(get('policy').innerHTML.includes('v2-green'));
 assert.ok(get('history').innerHTML.includes('h-green'));
});

test('status page Discord gate blocks polling when required & unverified, shows optional badge when verified, and stops polling on runtime 401 discord_auth_required',async()=>{
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 const statusHtml=fs.readFileSync(path.join(assets,'public-status.html'),'utf8');
 const statusCss=fs.readFileSync(path.join(assets,'public-status.css'),'utf8');

 // Static HTML & CSP compliance checks
 assert.ok(statusHtml.includes('<script id="publicStatusGate" type="application/json">{{PUBLIC_STATUS_GATE}}</script>'));
 assert.ok(statusHtml.includes('id="discordGateCard"'));
 assert.ok(statusHtml.includes('id="statusDiscordBadge"'));
 assert.ok(statusHtml.includes('id="statusContent"'));
 assert.ok(statusHtml.includes('<span id="discordGatePill" class="discord-gate-pill">尚未登录</span>'));
 assert.ok(statusHtml.includes('<h2 id="discordGateTitle">需要 Discord 登录验证</h2>'));
 assert.ok(statusHtml.includes('<span id="discordGateLoginText">使用 Discord 登录</span>'));
 assert.doesNotMatch(statusHtml,/\son[a-z]+\s*=/i,'public-status.html must have zero inline event handlers');
 assert.equal((statusCss.match(/!important/gi)||[]).length,0,'public-status.css must still contain zero !important');

 function mountStatusWithGate(gateObj,responder,opts={}){
  const els=new Map(),timers=new Map(),docListeners={},winListeners={},reqLog=[];
  let nextTimer=0,clock=20000,reloadCount=0;
  const store=new Map(opts.store||[]);
  const get=id=>{
   if(!els.has(id)){
    const el={
     id,value:id==='personalHistoryLimit'?'10':id==='historyLimit'?'20':'',
     textContent:'',className:'',hidden:id==='noticeModal'||id==='discordGateCard'||id==='statusDiscordBadge',
     disabled:false,href:'',src:'',attrs:{},dataset:{},events:{},
     classList:{add(){},remove(){}},
     addEventListener(n,f){(this.events[n]=this.events[n]||[]).push(f);},
     setAttribute(k,v){this.attrs[k]=String(v);if(k==='href')this.href=String(v);},
     getAttribute(k){return k in this.attrs?this.attrs[k]:null;},
     removeAttribute(k){delete this.attrs[k];if(k==='href')this.href='';if(k==='src')this.src='';},
     set innerHTML(v){this.html=v;},
     get innerHTML(){return this.html||'';}
    };
    els.set(id,el);
   }
   return els.get(id);
  };
  if(gateObj!==undefined){
   get('publicStatusGate').textContent=typeof gateObj==='string'?gateObj:JSON.stringify(gateObj);
  }
  const ctx=vm.createContext({
   document:{
    hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],
    addEventListener:(n,f)=>{(docListeners[n]=docListeners[n]||[]).push(f);}
   },
   window:{
    location:{origin:'https://status.example.test',reload:()=>{reloadCount++;}},
    localStorage:{getItem:k=>store.get(k)??null,setItem:(k,v)=>store.set(k,String(v)),removeItem:k=>store.delete(k)},
    addEventListener:(n,f)=>{(winListeners[n]=winListeners[n]||[]).push(f);}
   },
   Date:Object.assign(function(...a){return new Date(...(a.length?a:[clock]));},{now:()=>clock}),
   AbortController,
   setTimeout:(fn,delay)=>{timers.set(++nextTimer,{fn,at:clock+delay});return nextTimer;},
   clearTimeout:id=>timers.delete(id),
   fetch:async(url,fetchOpts)=>{
    reqLog.push({url,opts:fetchOpts});
    return responder(url,fetchOpts);
   }
  });
  vm.runInContext(fs.readFileSync(path.join(assets,'public-status.js'),'utf8'),ctx);
  return {
   get,timers,reqLog,reloads:()=>reloadCount,
   triggerFocus:()=>{for(const f of winListeners.focus||[])f();},
   triggerPageshow:()=>{for(const f of winListeners.pageshow||[])f();},
   tick:async()=>{
    const [id,item]=[...timers].sort((a,b)=>a[1].at-b[1].at)[0];
    timers.delete(id);clock=item.at;item.fn();
    await settle();await settle();
   }
  };
 }

 // 1. required=true && verified=false -> blocks polling & personal fetch, shows gate card, keeps notice button usable
 const hBlocked=mountStatusWithGate(
  {
   enabled:true,required:true,authenticated:true,verified:false,
   reason_code:'not_in_guild',reason:'',custom_notice:'<b>社区提示</b> 请先加群',
   credential_notice:'<自定义公告>\n欢迎访问 https://arena.example.test/guide 查看接入说明',
   login_url:'/auth/discord/login?return_to=%2Fstatus',
   user:{id:'100',username:'bob',display_name:'社区小蓝',avatar_url:''}
  },
  async(url)=>{
   if(url==='/auth/discord/logout')return {ok:true,status:200,json:async()=>({ok:true})};
   throw Error('must not poll while gate is locked: '+url);
  },
  {store:[['gpp_status_personal',JSON.stringify(['proj-a'])]]}
 );
 await settle();await settle();
 assert.equal(hBlocked.reqLog.length,0,'must not call /status/data or /status/personal when gate locked');
 assert.equal(hBlocked.timers.size,0,'must not schedule poll timers when gate locked');
 assert.ok(hBlocked.get('noticeModalBody').innerHTML.includes('&lt;自定义公告&gt;'),'unauthenticated /status notice modal must sync custom credential_notice from publicStatusGate');
 assert.ok(hBlocked.get('noticeModalBody').innerHTML.includes('<a href="https://arena.example.test/guide">https://arena.example.test/guide</a>'));
 assert.ok(!hBlocked.get('noticeModalBody').innerHTML.includes('Gemini Platform Proxy 在线代理服务'));
 assert.equal(hBlocked.get('discordGateCard').hidden,false);
 assert.equal(hBlocked.get('statusContent').hidden,true);
 assert.equal(hBlocked.get('liveBadge').hidden,true);
 assert.equal(hBlocked.get('refresh').hidden,true);
 assert.equal(hBlocked.get('pause').hidden,true);
 assert.equal(hBlocked.get('statusDiscordBadge').hidden,true);
 assert.equal(hBlocked.get('discordGateNotice').textContent,'<b>社区提示</b> 请先加群');
 assert.equal(hBlocked.get('discordGateNotice').innerHTML,'');
 assert.equal(hBlocked.get('discordGatePill').textContent,'不符合身份要求');
 assert.equal(hBlocked.get('discordGateReason').hidden,false);
 assert.equal(hBlocked.get('discordGateReason').textContent,'不符合身份要求');
 assert.equal(hBlocked.get('discordGateAccount').hidden,false);
 assert.equal(hBlocked.get('discordGateDisplayName').textContent,'社区小蓝');
 assert.equal(hBlocked.get('discordGateUsername').textContent,'@bob');
 assert.equal(hBlocked.get('discordGateLoginBtn').href,'/auth/discord/login?return_to=%2Fstatus');
 // Notice modal does not auto-cover gate, but manual open button works
 assert.equal(hBlocked.get('noticeModal').hidden,true);
 for(const fn of hBlocked.get('openNoticeBtn').events.click||[])fn();
 assert.equal(hBlocked.get('noticeModal').hidden,false);
 // Focus / pageshow / pause click must NOT start polling while locked
 hBlocked.triggerFocus();hBlocked.triggerPageshow();
 for(const fn of hBlocked.get('pause').events.click||[])fn();
 await settle();
 assert.equal(hBlocked.reqLog.length,0);
 assert.equal(hBlocked.timers.size,0);
 // Logout button works inside gate card
 for(const fn of hBlocked.get('discordGateLogoutBtn').events.click||[])await fn();
 assert.equal(hBlocked.reqLog.length,1);
 assert.equal(hBlocked.reqLog[0].url,'/auth/discord/logout');
 assert.equal(hBlocked.reqLog[0].opts.credentials,'same-origin');
 assert.equal(hBlocked.reloads(),1);

 // 2. required=false && enabled=true && verified=true -> normal polling + optional header verified badge + logout
 const okStatusPayload={
  refresh:{pause_when_unfocused:true},updated_at:20000,history_available:true,
  run:{since:1,requests:2,success:2,errors:0,canceled:0},
  policy:{enabled:true,retry_interval_seconds:3,switch_after_429:4},
  active:[],active_columns:[],history:[],history_columns:[]
 };
 const hOptional=mountStatusWithGate(
  {
   enabled:true,required:false,authenticated:true,verified:true,
   user:{id:'200',username:'alice',display_name:'社区爱丽丝',avatar_url:'https://cdn.discordapp.com/avatars/200/x.png'}
  },
  async(url)=>{
   if(url==='/auth/discord/logout')return {ok:true,status:200,json:async()=>({ok:true})};
   return {ok:true,status:200,json:async()=>okStatusPayload};
  }
 );
 await settle();await settle();
 assert.equal(hOptional.get('discordGateCard').hidden,true);
 assert.equal(hOptional.get('statusContent').hidden,false);
 assert.equal(hOptional.get('statusDiscordBadge').hidden,false);
 assert.equal(hOptional.get('statusDiscordLabel').textContent,'已验证: 社区爱丽丝');
 assert.equal(hOptional.reqLog[0].url,'/status/data');
 assert.equal(hOptional.reqLog[0].opts.credentials,'same-origin');
 for(const fn of hOptional.get('statusDiscordLogoutBtn').events.click||[])await fn();
 assert.equal(hOptional.reqLog.at(-1).url,'/auth/discord/logout');
 assert.equal(hOptional.reloads(),1);

 // 3. Runtime 401 discord_auth_required on /status/data stops polling and switches back to gate card
 let pollCount=0;
 const hRevoked=mountStatusWithGate(
  {
   enabled:true,required:true,authenticated:true,verified:true,
   login_url:'/auth/discord/login?return_to=%2Fstatus',
   user:{id:'300',username:'carol',display_name:'卡罗尔'}
  },
  async()=>{
   pollCount++;
   if(pollCount===1)return {ok:true,status:200,json:async()=>okStatusPayload};
   return {
    ok:false,status:401,
    json:async()=>({error:{code:'discord_auth_required',reason_code:'revoked',message:'你的验证状态已被管理员吊销，请重新登录'}})
   };
  }
 );
 await settle();await settle();
 assert.equal(hRevoked.get('statusContent').hidden,false);
 assert.equal(hRevoked.timers.size,1);
 await hRevoked.tick();
 assert.equal(hRevoked.timers.size,0,'must stop all polling timers after 401 discord_auth_required');
 assert.equal(hRevoked.get('statusContent').hidden,true);
 assert.equal(hRevoked.get('discordGateCard').hidden,false);
 assert.equal(hRevoked.get('statusDiscordBadge').hidden,true);
 assert.equal(hRevoked.get('discordGateReason').textContent,'你的验证状态已被管理员吊销，请重新登录');
 assert.equal(hRevoked.get('discordGatePill').textContent,'需要重新验证');

 // 3b. Plain not_logged_in hides default reason box, showing only custom_notice (if provided)
 const hNotLogged=mountStatusWithGate(
  {
   enabled:true,required:true,authenticated:false,verified:false,
   reason_code:'not_logged_in',reason:'请先使用 Discord 账号登录并完成社区身份验证',custom_notice:'',
   login_url:'/auth/discord/login?return_to=%2Fstatus'
  },
  async()=>{throw Error('must not poll');}
 );
 await settle();
 assert.equal(hNotLogged.get('discordGateCard').hidden,false);
 assert.equal(hNotLogged.get('discordGatePill').textContent,'尚未登录');
 assert.equal(hNotLogged.get('discordGateLoginText').textContent,'使用 Discord 登录');
 assert.equal(hNotLogged.get('discordGateReason').hidden,true);
 assert.equal(hNotLogged.get('discordGateNotice').hidden,true);

 // 4. Runtime 401 discord_auth_required on /status/personal also stops polling and switches to gate card
 const hPersonalRevoked=mountStatusWithGate(
  {
   enabled:true,required:true,authenticated:true,verified:true,
   login_url:'/auth/discord/login?return_to=%2Fstatus',
   user:{id:'400',username:'dave',display_name:'戴夫'}
  },
  async(url)=>{
   if(url==='/status/personal'){
    return {
     ok:false,status:401,
     text:async()=>JSON.stringify({error:{code:'discord_auth_required',reason_code:'expired',message:'通行证已过期，请重新验证'}})
    };
   }
   return {ok:true,status:200,json:async()=>okStatusPayload};
  }
 );
 await settle();await settle();
 assert.equal(hPersonalRevoked.timers.size,1);
 hPersonalRevoked.get('personalQueryInput').value='proj-dave';
 for(const fn of hPersonalRevoked.get('personalQueryBtn').events.click||[])await fn();
 await settle();await settle();
 assert.equal(hPersonalRevoked.timers.size,0,'personal 401 discord_auth_required must stop polling');
 assert.equal(hPersonalRevoked.get('statusContent').hidden,true);
 assert.equal(hPersonalRevoked.get('discordGateCard').hidden,false);
 assert.equal(hPersonalRevoked.get('discordGateReason').textContent,'通行证已过期，请重新验证');
 assert.equal(hPersonalRevoked.get('discordGatePill').textContent,'代理密码已过期');
 assert.equal(hPersonalRevoked.get('discordGateLoginText').textContent,'使用 Discord 续期代理密码');

 // 5. identity_not_met maps to unified reason text without leaking guild/role requirement
 const hIdentity=mountStatusWithGate(
  {
   enabled:true,required:true,authenticated:true,verified:false,
   reason_code:'identity_not_met',reason:'',
   login_url:'/auth/discord/login?return_to=%2Fstatus',
   user:{id:'500',username:'eve',display_name:'Eve'}
  },
  async()=>{throw Error('must not poll');}
 );
 await settle();
 assert.equal(hIdentity.get('discordGatePill').textContent,'不符合身份要求');
 assert.equal(hIdentity.get('discordGateReason').textContent,'不符合身份要求');
 assert.equal(hIdentity.get('discordGateLoginText').textContent,'使用 Discord 登录');
});

test('leaderboard switches between ranks 1-5 and 6-10 using global rank-1 scale, preserves page across tab changes, and handles <=5 empty page',async()=>{
 const makeWinners=n=>Array.from({length:n},(_,i)=>({
  username:`player-${i+1}`,
  success:(n-i)*10,
  most_used_model:'gemini-4-argon'
 }));
 const winners10=makeWinners(10); // player-1=100, player-6=50 -> 50% of rank 1, player-10=10 -> 10% of rank 1
 const rateLimits3=[
  {username:'rl-1',requests:5,total_429:12,max_single_429:5,max_wait_ms:5000,total_wait_ms:10000},
  {username:'rl-2',requests:4,total_429:6,max_single_429:3,max_wait_ms:3000,total_wait_ms:6000},
  {username:'rl-3',requests:2,total_429:1,max_single_429:1,max_wait_ms:1000,total_wait_ms:1000}
 ];
 const payload={
  refresh:{pause_when_unfocused:false},updated_at:30000,history_available:true,
  run:{since:1,requests:100,success:90,errors:10,canceled:0},
  policy:{enabled:true,retry_interval_seconds:3,switch_after_429:4},
  leaderboard:{winners:winners10,rate_limits:rateLimits3,fastest:[],hardest:[],spending:[]},
  active:[],active_columns:[],history:[],history_columns:[]
 };
 const h=harness();
 h.setData(payload);
 await settle();await settle();
 await h.tick(5);

 // Default page shows 1-5
 let html1=h.get('leaderboard').innerHTML;
 assert.ok(html1.includes('1–5 名')&&html1.includes('6–10 名'));
 assert.ok(html1.includes('data-rank="1"')&&html1.includes('<span class="lb-rank">1</span>')&&html1.includes('player-1'));
 assert.ok(html1.includes('data-rank="5"')&&html1.includes('<span class="lb-rank">5</span>')&&html1.includes('player-5'));
 assert.ok(!html1.includes('player-6'));

 // Switch to 6-10 via delegated click on #leaderboard
 h.get('leaderboard').events.click({target:{dataset:{lbpage:'1'}}});
 let html2=h.get('leaderboard').innerHTML;
 assert.ok(!html2.includes('>player-1<'));
 assert.ok(!html2.includes('data-rank="1"')&&!html2.includes('data-rank="2"')&&!html2.includes('data-rank="3"'),'ranks 6-10 must not get top-3 medal styling');
 assert.ok(html2.includes('data-rank="6"')&&html2.includes('<span class="lb-rank">6</span>')&&html2.includes('>player-6<'));
 assert.ok(html2.includes('data-rank="10"')&&html2.includes('<span class="lb-rank">10</span>')&&html2.includes('>player-10<'));
 const statusCssText=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.css'),'utf8');
 assert.ok(statusCssText.includes('.lb-row[data-rank="1"] .lb-rank')&&!statusCssText.includes('.lb-row:nth-child(1) .lb-rank'));
 // Progress bar scale must stay anchored to global #1 (player-1=100 -> player-6=50%, player-10=10%)
 assert.ok(html2.includes('style="--lb-pct:50%"'),'rank 6 (50 vs #1=100) must use global #1 scale (50%)');
 assert.ok(html2.includes('style="--lb-pct:10%"'),'rank 10 (10 vs #1=100) must use global #1 scale (10%)');

 // Switching sidebar tab preserves 6-10 state: on a 3-item board it stays on 6-10 empty state
 h.get('lbTab1').events.click();
 let htmlRl2=h.get('leaderboard').innerHTML;
 const rlBoardChunk=htmlRl2.split('data-lb-board="1"')[1].split('data-lb-board="2"')[0];
 assert.ok(!rlBoardChunk.includes('rl-1'),'preserving 6-10 on <=5 board must not repeat 1-5 rows');
 assert.ok(rlBoardChunk.includes('暂无上榜记录'),'preserving 6-10 on <=5 board must show empty board message');
 // Switching back to 1-5 shows the 3 rows on tab 1
 h.get('leaderboard').events.click({target:{dataset:{lbpage:'0'}}});
 let htmlRl1=h.get('leaderboard').innerHTML;
 const rlBoardChunk1=htmlRl1.split('data-lb-board="1"')[1].split('data-lb-board="2"')[0];
 assert.ok(rlBoardChunk1.includes('rl-1')&&rlBoardChunk1.includes('rl-3'));
});

test('status page hides .public-header and centers <main> when show_header_when_unauthenticated is false under active gate, and restores otherwise',async()=>{
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 const statusCss=fs.readFileSync(path.join(assets,'public-status.css'),'utf8');
 assert.ok(statusCss.includes('main.discord-gate-centered'),'public-status.css must define main.discord-gate-centered');
 assert.ok(statusCss.includes('min-height: 100dvh'));
 assert.equal((statusCss.match(/!important/gi)||[]).length,0,'public-status.css must still contain zero !important');

 function mountHeaderTest(gateObj,responder){
  const els=new Map(),timers=new Map();
  let nextTimer=0,clock=30000;
  const makeNode=(id)=>{
   const cls=new Set();
   return {
    id,value:'',textContent:'',className:'',hidden:id==='noticeModal'||id==='discordGateCard'||id==='statusDiscordBadge',
    disabled:false,href:'',src:'',attrs:{},dataset:{},events:{},
    classList:{add:c=>cls.add(c),remove:c=>cls.delete(c),contains:c=>cls.has(c)},
    addEventListener(n,f){(this.events[n]=this.events[n]||[]).push(f);},
    setAttribute(k,v){this.attrs[k]=String(v);if(k==='href')this.href=String(v);},
    getAttribute(k){return k in this.attrs?this.attrs[k]:null;},
    removeAttribute(k){delete this.attrs[k];},
    set innerHTML(v){this.html=v;},
    get innerHTML(){return this.html||'';}
   };
  };
  const headerEl=makeNode('publicHeader');
  const mainEl=makeNode('publicMain');
  const get=id=>{if(!els.has(id))els.set(id,makeNode(id));return els.get(id);};
  get('publicStatusGate').textContent=JSON.stringify(gateObj);
  const ctx=vm.createContext({
   document:{
    hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],
    querySelector:sel=>sel==='.public-header'?headerEl:(sel==='main'?mainEl:null),
    addEventListener(){}
   },
   window:{
    location:{origin:'https://status.example.test',reload(){}},
    localStorage:{getItem:()=>null,setItem(){},removeItem(){}},
    addEventListener(){}
   },
   Date:Object.assign(function(...a){return new Date(...(a.length?a:[clock]));},{now:()=>clock}),
   AbortController,
   setTimeout:(fn,delay)=>{timers.set(++nextTimer,{fn,at:clock+delay});return nextTimer;},
   clearTimeout:id=>timers.delete(id),
   fetch:responder||(async()=>{throw Error('unexpected fetch');})
  });
  vm.runInContext(fs.readFileSync(path.join(assets,'public-status.js'),'utf8'),ctx);
  return {
   get,headerEl,mainEl,timers,
   tick:async()=>{
    const [id,item]=[...timers].sort((a,b)=>a[1].at-b[1].at)[0];
    timers.delete(id);clock=item.at;item.fn();
    await settle();await settle();
   }
  };
 }

 // 1. Unauthenticated + show_header_when_unauthenticated=false -> hides header and adds centered class
 const hHidden=mountHeaderTest({
  enabled:true,required:true,authenticated:false,verified:false,
  show_header_when_unauthenticated:false,
  reason_code:'not_logged_in',login_url:'/auth/discord/login?return_to=%2Fstatus'
 });
 await settle();
 assert.equal(hHidden.headerEl.hidden,true);
 assert.equal(hHidden.mainEl.classList.contains('discord-gate-centered'),true);

 // 2. Unauthenticated + show_header_when_unauthenticated=true (or omitted) -> keeps header visible and not centered
 const hShown=mountHeaderTest({
  enabled:true,required:true,authenticated:false,verified:false,
  reason_code:'not_logged_in',login_url:'/auth/discord/login?return_to=%2Fstatus'
 });
 await settle();
 assert.equal(hShown.headerEl.hidden,false);
 assert.equal(hShown.mainEl.classList.contains('discord-gate-centered'),false);

 // 3. Verified -> restores header and removes centered class; runtime 401 re-hides header when false
 let reqNum=0;
 const hRuntime=mountHeaderTest(
  {
   enabled:true,required:true,authenticated:true,verified:true,
   show_header_when_unauthenticated:false,
   user:{id:'700',username:'neo',display_name:'Neo'}
  },
  async()=>{
   reqNum++;
   if(reqNum===1)return {ok:true,status:200,json:async()=>({refresh:{},updated_at:30000,run:{},policy:{},active:[],active_columns:[],history:[],history_columns:[]})};
   return {ok:false,status:401,json:async()=>({error:{code:'discord_auth_required',reason_code:'session_expired',message:'已过期'}})};
  }
 );
 await settle();await settle();
 assert.equal(hRuntime.headerEl.hidden,false);
 assert.equal(hRuntime.mainEl.classList.contains('discord-gate-centered'),false);
 await hRuntime.tick();
 assert.equal(hRuntime.headerEl.hidden,true);
 assert.equal(hRuntime.mainEl.classList.contains('discord-gate-centered'),true);
});

test('success_rate_include_canceled switches run metrics, 72h hourly bars and readout cleanly between include/exclude canceled modes with intercepted notes',async()=>{
 const h=harness();await settle();await settle();
 const curHour=Date.UTC(2026,11,8,16,0,0)/1000;
 const startHour=curHour-71*3600;
 const buckets=Array.from({length:72},(_,i)=>({hour:startHour+i*3600,requests:0,success:0,canceled:0}));
 // Bucket 2: 10 req, 6 ok, 2 canceled => include: 60.00% (mid), exclude: 6/8 = 75.00% (high)
 buckets[2]={hour:startHour+2*3600,requests:10,success:6,canceled:2};
 // Bucket 3: 3 req, 0 ok, 3 canceled => include: 0.00% (low is-zero), exclude: 0/0 (empty)
 buckets[3]={hour:startHour+3*3600,requests:3,success:0,canceled:3};
 // Bucket 71 (current): 5 req, 3 ok, 1 canceled => include: 60.00% (mid), exclude: 3/4 = 75.00% (high)
 buckets[71]={hour:curHour,requests:5,success:3,canceled:1};

 // 1. Include canceled = true (and intercepted > 0)
 h.setData({
  success_rate_include_canceled:true,
  run:{since:1,requests:10,success:6,errors:4,canceled:2,intercepted:3},
  run_today:{since:1,requests:10,success:6,errors:4,canceled:2,intercepted:4},
  run_yesterday:{since:1,requests:3,success:0,errors:3,canceled:3,intercepted:0},
  hourly_success_72h:{timezone:'UTC+8',hours:72,buckets}
 });
 await h.tick(5);

 const runInc=h.get('run').innerHTML;
 assert.ok(runInc.includes('<span>总请求次数</span><strong class="">10</strong><small class="metric-note">另请求非法 3 条</small>'));
 assert.ok(runInc.includes('<span>失败（含取消）</span><strong class="">4</strong><small class="metric-note">其中取消 2 条</small>'));
 assert.ok(runInc.includes('<span>成功率（含取消）</span><strong class="">60.00%</strong>'));
 assert.ok(h.get('runToday').innerHTML.includes('另请求非法 4 条'));
 assert.ok(!h.get('runYesterday').innerHTML.includes('另请求非法'));
 assert.ok(h.get('runYesterday').innerHTML.includes('0.00%'));

 const hourlyInc=h.get('loadHourly').innerHTML;
 assert.ok(hourlyInc.includes('<strong>近72小时每小时成功率（含取消） · UTC+8</strong>'));
 assert.ok(hourlyInc.includes('当前小时成功率 <b class="hourly-val tone-mid">60.00%</b>'));
 assert.ok(hourlyInc.includes('tone-mid" style="--bar-h:60%"'));
 assert.ok(hourlyInc.includes('tone-low is-zero" style="--bar-h:0%"'));

 // Scrub bucket 2 in include-canceled mode
 const loadHourlyEl=h.get('loadHourly');
 const readoutEl=h.get('loadHourlyReadout');
 readoutEl.style={setProperty(){}};
 readoutEl.offsetWidth=200;
 loadHourlyEl.getBoundingClientRect=()=>({left:0,right:720,width:720});
 loadHourlyEl.querySelector=sel=>sel==='.load-hourly-bars'||sel==='.load-hourly-plot'?{getBoundingClientRect:()=>({left:0,width:720})}:null;
 loadHourlyEl.querySelectorAll=sel=>sel==='.load-hourly-slot'?Array.from({length:72},(_,i)=>({getBoundingClientRect:()=>({left:i*10,width:7})})):[];
 loadHourlyEl.events.pointermove({
  pointerType:'mouse',
  clientX:25,
  target:{closest:sel=>sel==='.load-hourly-plot'?{}:sel==='[data-hourly-idx]'?{dataset:{hourlyIdx:'2'}}:null}
 });
 assert.ok(readoutEl.innerHTML.includes('60.00%'));
 assert.ok(readoutEl.innerHTML.includes('含取消'));
 assert.ok(readoutEl.innerHTML.includes('取消 2 条'));

 // 2. Switch to success_rate_include_canceled = false with IDENTICAL buckets payload
 h.setData({success_rate_include_canceled:false});
 await h.tick(5);

 const runExc=h.get('run').innerHTML;
 assert.ok(runExc.includes('<span>总请求次数</span><strong class="">10</strong><small class="metric-note">另请求非法 3 条</small>'));
 assert.ok(runExc.includes('<span>失败（不含取消）</span><strong class="">2</strong><small class="metric-note">另取消 2 条</small>'));
 assert.ok(runExc.includes('<span>成功率（不含取消）</span><strong class="">75.00%</strong>'));
 // All-canceled yesterday window yields '-' instead of 0% or NaN
 assert.ok(h.get('runYesterday').innerHTML.includes('<span>失败（不含取消）</span><strong class="">0</strong><small class="metric-note">另取消 3 条</small>'));
 assert.ok(h.get('runYesterday').innerHTML.includes('<span>成功率（不含取消）</span><strong class="">-</strong>'));
 assert.ok(!h.get('runYesterday').innerHTML.includes('NaN'));

 const hourlyExc=h.get('loadHourly').innerHTML;
 assert.ok(hourlyExc.includes('<strong>近72小时每小时成功率（不含取消） · UTC+8</strong>'));
 assert.ok(hourlyExc.includes('当前小时成功率 <b class="hourly-val tone-high">75.00%</b>'));
 // Bucket 2 switches from 60% mid to 75% high; bucket 3 (all canceled) becomes empty slot
 assert.ok(hourlyExc.includes('tone-high" style="--bar-h:75%"'));
 assert.ok(!hourlyExc.includes('tone-low is-zero'));
 // Active readout refreshes immediately to exclude-canceled scope
 assert.ok(hourlyExc.includes('75.00%'));
 assert.ok(hourlyExc.includes('不含取消'));
 assert.ok(hourlyExc.includes('取消 2 条'));

 // Hovering all-canceled bucket 3 under exclude-canceled shows '无有效请求' + canceled count
 loadHourlyEl.events.pointermove({
  pointerType:'mouse',
  clientX:35,
  target:{closest:sel=>sel==='.load-hourly-plot'?{}:sel==='[data-hourly-idx]'?{dataset:{hourlyIdx:'3'}}:null}
 });
 assert.ok(readoutEl.innerHTML.includes('无有效请求'));
 assert.ok(readoutEl.innerHTML.includes('不含取消'));
 assert.ok(readoutEl.innerHTML.includes('取消 3 条'));
});

test('personal summary and model breakdown switch denominators, column titles and display intercepted counts accurately',async()=>{
 const storeMap=new Map([['gpp_status_personal',JSON.stringify(['proj-dual'])]]);
 const els=new Map(),timers=new Map();
 let next=0,clock=10000,includeFlag=true,personalFetches=0;
 const get=id=>{
  if(!els.has(id)){
   els.set(id,{
    id,value:id==='personalHistoryLimit'?'10':'',textContent:'',className:'',hidden:false,disabled:false,writes:0,attrs:{},events:{},
    addEventListener(n,f){(this.events[n]=this.events[n]||[]).push(f);},
    setAttribute(k,v){this.attrs[k]=v;},
    set innerHTML(v){this.html=v;this.writes++;},
    get innerHTML(){return this.html||'';}
   });
  }
  return els.get(id);
 };
 const personalBase={
  found:true,range:'today',since_ms:1000,updated_at:10000,merged_count:1,
  identities:[{label:'proj-dual',matched_by:'project_id'}],
  display_names:['proj-dual'],
  summary:{
   requests:10,success:6,errors:4,canceled:2,intercepted:5,
   prompt_tokens:100,output_tokens:200,cached_tokens:20,
   cost_usd:1.2,cost_cny:8.6,avg_first_ms:300,avg_attempt_ms:200,avg_total_ms:1200,avg_tps:50,
   models:[
    {model:'gemini-4-argon',requests:8,success:6,canceled:2,intercepted:3,prompt_tokens:80,output_tokens:200,thought_tokens:20,cost_usd:1.0,cost_cny:7.2,avg_first_ms:300,avg_tps:50,total_429:1},
    {model:'gemini-4-cancel-only',requests:2,success:0,canceled:2,intercepted:0,prompt_tokens:20,output_tokens:0,thought_tokens:0,cost_usd:0.2,cost_cny:1.4,avg_first_ms:0,avg_tps:null,total_429:0}
   ]
  },
  today_ranks:{},active:[],active_columns:[],history:[],history_total:0,history_page:1,history_limit:10,history_columns:[]
 };
 const ctx=vm.createContext({
  document:{hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],addEventListener(){}},
  window:{localStorage:{getItem:k=>storeMap.get(k)??null,setItem:(k,v)=>storeMap.set(k,String(v)),removeItem:k=>storeMap.delete(k)},addEventListener(){}},
  Date:Object.assign(function(...a){return new Date(...(a.length?a:[clock]));},{now:()=>clock}),
  AbortController,
  setTimeout:(fn,d)=>{timers.set(++next,{fn,at:clock+d});return next;},
  clearTimeout:id=>timers.delete(id),
  fetch:async url=>{
   if(url==='/status/personal'){
    personalFetches++;
    return {ok:true,status:200,json:async()=>({...personalBase,success_rate_include_canceled:includeFlag})};
   }
   return {ok:true,status:200,json:async()=>({refresh:{pause_when_unfocused:true},updated_at:clock,history_available:true,success_rate_include_canceled:includeFlag,run:{since:1,requests:10,success:6,errors:4,canceled:2},policy:{enabled:true,retry_interval_seconds:3,switch_after_429:4},active:[],active_columns:[],history:[],history_columns:[]})};
  }
 });
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.js'),'utf8'),ctx);
 await settle();await settle();

 // 1. Include canceled = true
 const mInc=get('personalMetrics').innerHTML;
 assert.ok(mInc.includes('<span>请求次数</span><strong class="">10</strong><small class="metric-note">另请求非法 5 条</small>'));
 assert.ok(mInc.includes('<span>失败（含取消）</span><strong class="">4</strong><small class="metric-note">其中取消 2 条</small>'));
 assert.ok(mInc.includes('<span>成功率（含取消）</span><strong class="">60.00%</strong>'));
 const modInc=get('personalModels').innerHTML;
 assert.ok(modInc.includes('<th>请求非法</th>'));
 assert.ok(modInc.includes('<th>成功率（含取消）</th>'));
 assert.ok(modInc.includes('<span class="intercept-count">3</span>'));
 assert.ok(modInc.includes('75.00%')); // 6/8
 assert.ok(modInc.includes('0.00%'));  // 0/2

 // 2. Hot-toggle to includeFlag = false -> next 5s full poll immediately refreshes /status/personal without waiting 15s
 const fetchesBeforeToggle=personalFetches;
 includeFlag=false;
 for(let i=0;i<5;i++){
  const [id,item]=[...timers].sort((a,b)=>a[1].at-b[1].at)[0];
  timers.delete(id);clock=item.at;item.fn();
  await settle();await settle();
 }
 assert.equal(personalFetches,fetchesBeforeToggle+1,'toggling success_rate_include_canceled on /status/data must trigger immediate personal stats sync');

 const mExc=get('personalMetrics').innerHTML;
 assert.ok(mExc.includes('<span>请求次数</span><strong class="">10</strong><small class="metric-note">另请求非法 5 条</small>'));
 assert.ok(mExc.includes('<span>失败（不含取消）</span><strong class="">2</strong><small class="metric-note">另取消 2 条</small>'));
 assert.ok(mExc.includes('<span>成功率（不含取消）</span><strong class="">75.00%</strong>'));
 const modExc=get('personalModels').innerHTML;
 assert.ok(modExc.includes('<th>成功率（不含取消）</th>'));
 assert.ok(modExc.includes('100.00%')); // 6/(8-2)
 assert.ok(modExc.includes('<td class="col-number">-</td>')); // 0/(2-2) -> '-'
 assert.ok(!modExc.includes('NaN'));
});

test('recent request table renders 请求非法 (｀д´) purple badge, 超时收尾 (¬_¬) yellow badge, clean colored finish text without truncated subtext, and single-line detail modal',async()=>{
 const assets=path.join(__dirname,'../internal/infra/admin/assets');
 const statusJs=fs.readFileSync(path.join(assets,'public-status.js'),'utf8');
 const statusCss=fs.readFileSync(path.join(assets,'public-status.css'),'utf8');
 assert.ok(!statusJs.includes('本地拦截'),'public-status.js must never contain forbidden term 本地拦截');
 assert.ok(!statusCss.includes('本地拦截'),'public-status.css must never contain forbidden term 本地拦截');
 assert.ok(statusCss.includes('.finish-intercept'),'public-status.css must define .finish-intercept purple text style');
 assert.equal((statusCss.match(/!important/gi)||[]).length,0,'public-status.css must keep zero !important');

 const els=new Map(),copied=[];
 const get=id=>{
  if(!els.has(id)){
   els.set(id,{
    id,value:'',textContent:'',className:'',hidden:false,disabled:false,open:false,attrs:{},events:{},
    addEventListener(n,f){(this.events[n]=this.events[n]||[]).push(f);},
    setAttribute(k,v){this.attrs[k]=v;},
    showModal(){this.open=true;},
    close(){this.open=false;},
    set innerHTML(v){this.html=v;},
    get innerHTML(){return this.html||'';}
   });
  }
  return els.get(id);
 };
 const historyCols=[
  {id:'result',label:'结果',kind:'text'},
  {id:'raw_status',label:'处理状态',kind:'text'},
  {id:'finish_reason',label:'结束原因',kind:'finish'},
  {id:'status',label:'HTTP 状态码',kind:'number'},
 ];
 const historyRows=[
  {
   local_intercept:true,
   result:'请求非法',
   raw_status:'请求非法 (｀д´)',
   finish_reason:{label:'请求非法',detail:'HTTP 403 | 请求触发拦截规则 <413> AIzaSySecretTokenShouldHide12345 | 请调整输入内容后重试'},
   status:403
  },
  {
   result:'请求非法',
   raw_status:'请求非法',
   finish_reason:null,
   error_reason:'HTTP 400 | 输入超过上限 | 请精简输入内容',
   status:400
  },
  {
   local_intercept:false,
   result:'成功',
   raw_status:'超时收尾 (¬_¬)',
   finish_reason:{label:'超时收尾',detail:'已达到服务端设定的最大处理时长（595 秒），已主动结束并附加提示'},
   status:200
  },
  {
   local_intercept:false,
   result:'成功',
   raw_status:'超时收尾',
   finish_reason:{label:'超时收尾',detail:'已自动结束输出'},
   status:200
  },
  {
   local_intercept:false,
   result:'失败',
   raw_status:'失败收场 (つд⊂)',
   finish_reason:{label:'HTTP 400',detail:'HTTP 400 | 请求参数格式错误（项目 proj-public-01） | 请检查后重试 | INVALID_ARGUMENT: bad field'},
   status:400
  }
 ];
 const ctx=vm.createContext({
  document:{hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],addEventListener(){}},
  window:{getSelection:()=>'',addEventListener(){}},
  navigator:{clipboard:{writeText:async text=>copied.push(text)}},
  Date:Object.assign(function(...a){return new Date(...(a.length?a:[10000]));},{now:()=>10000}),
  AbortController,
  setTimeout:()=>1,
  clearTimeout(){},
  fetch:async()=>({
   ok:true,status:200,
   json:async()=>({
    refresh:{pause_when_unfocused:true},updated_at:10000,history_available:true,
    run:{since:1,requests:3,success:2,errors:1,canceled:0,intercepted:2},
    policy:{enabled:true,retry_interval_seconds:3,switch_after_429:4},
    active:[],active_columns:[],
    history_columns:historyCols,
    history:historyRows
   })
  })
 });
 vm.runInContext(statusJs,ctx);
 await settle();await settle();

 const histHtml=get('history').innerHTML;
 assert.ok(!histHtml.includes('本地拦截'));
 assert.ok(!histHtml.includes('intercept-summary'),'table cells must never render truncated intercept-summary subtext');
 assert.ok(!histHtml.includes('intercept-cell'),'table cells must not wrap pills in intercept-cell');
 assert.ok(!histHtml.includes('AIzaSySecretTokenShouldHide12345'),'secret in intercept reason must be masked');
 assert.ok(histHtml.includes('[已隐藏凭据]'));
 assert.ok(histHtml.includes('&lt;413&gt;'));
 // Two intercepted rows get is-intercepted row class, purple 请求非法 (｀д´) status badge, and clean purple finish-intercept text
 assert.equal((histHtml.match(/class="detail-row is-intercepted"/g)||[]).length,2);
 assert.equal((histHtml.match(/<span class="pvp-state pvp-intercept">请求非法 \(｀д´\)<\/span>/g)||[]).length,2,'both new and legacy 请求非法 raw_status must show 请求非法 (｀д´) purple badge');
 assert.equal((histHtml.match(/<span class="pvp-state pvp-intercept">请求非法<\/span>/g)||[]).length,2,'result column keeps clean purple badge without subtext');
 assert.equal((histHtml.match(/<span class="finish-intercept" title="[^"]+">请求非法<\/span>/g)||[]).length,2,'finish_reason column must render pure purple text .finish-intercept without badge or subtext');
 // Both new and legacy 超时收尾 rows get yellow 超时收尾 (¬_¬) badge and amber .finish-warning text
 assert.equal((histHtml.match(/<span class="pvp-state pvp-yellow">超时收尾 \(¬_¬\)<\/span>/g)||[]).length,2,'both new and legacy 超时收尾 raw_status must show 超时收尾 (¬_¬) yellow badge');
 assert.equal((histHtml.match(/<span class="finish-warning" title="[^"]+">超时收尾<\/span>/g)||[]).length,2,'超时收尾 finish_reason must render amber .finish-warning text');
 // 4xx/5xx row stays pvp-red / finish-error with four-part detail preserved (including public project_id)
 assert.ok(histHtml.includes('<span class="pvp-state pvp-red">失败收场 (つд⊂)</span>'));
 assert.ok(histHtml.includes('<span class="finish-error" title="HTTP 400 | 请求参数格式错误（项目 proj-public-01） | 请检查后重试 | INVALID_ARGUMENT: bad field">HTTP 400</span>'));
 // Ensure intercepted rows never get finish-error or pvp-red
 const trList=histHtml.split('<tr ');
 const interceptTr1=trList.find(s=>s.includes('请求触发拦截规则'));
 const interceptTr2=trList.find(s=>s.includes('输入超过上限'));
 assert.ok(interceptTr1 && !interceptTr1.includes('pvp-red') && !interceptTr1.includes('finish-error'));
 assert.ok(interceptTr2 && !interceptTr2.includes('pvp-red') && !interceptTr2.includes('finish-error'));

 // 1. Opening detail modal on intercepted row: finish_reason shows pure purple text (NO pill) + single-line .detail-reason-raw, raw_status shows 请求非法 (｀д´) purple badge
 const openDetailIdx=idx=>{
  const fakeTr={dataset:{detailTable:'history',detailIdx:String(idx)}};
  for(const fn of get('history').events.click||[]){
   fn({target:{closest:sel=>sel==='tr[data-detail-table]'?fakeTr:null}});
  }
 };
 openDetailIdx(0);
 assert.equal(get('rowDetailModal').open,true);
 const interceptDetailHtml=get('rowDetailBody').innerHTML;
 assert.ok(interceptDetailHtml.includes('<span class="pvp-state pvp-intercept">请求非法 (｀д´)</span>'));
 assert.ok(interceptDetailHtml.includes('<span class="finish-intercept">请求非法</span><div class="detail-reason-raw">HTTP 403 | 请求触发拦截规则 &lt;413&gt; [已隐藏凭据] | 请调整输入内容后重试</div>'));
 assert.ok(!interceptDetailHtml.includes('finish-error'));
 assert.ok(!interceptDetailHtml.includes('本地拦截'));
 assert.equal((interceptDetailHtml.match(/class="detail-reason-raw"/g)||[]).length,1,'result column must not duplicate detail-reason-raw when finish_reason is present');
 for(const fn of get('copyRowDetailBtn').events.click||[])await fn();
 assert.equal(copied.length,1);
 assert.ok(copied[0].includes('处理状态：请求非法 (｀д´)'));
 assert.ok(copied[0].includes('结束原因：请求非法 (HTTP 403 | 请求触发拦截规则 <413> [已隐藏凭据] | 请调整输入内容后重试)'));
 assert.ok(!copied[0].includes('AIzaSySecretTokenShouldHide12345'));

 // 2. Opening detail modal on 超时收尾 row: yellow badge + amber finish-warning text + single-line detail-reason-raw
 openDetailIdx(2);
 const timeoutDetailHtml=get('rowDetailBody').innerHTML;
 assert.ok(timeoutDetailHtml.includes('<span class="pvp-state pvp-yellow">超时收尾 (¬_¬)</span>'));
 assert.ok(timeoutDetailHtml.includes('<span class="finish-warning">超时收尾</span><div class="detail-reason-raw">已达到服务端设定的最大处理时长（595 秒），已主动结束并附加提示</div>'));

 // 3. Opening detail modal on 4xx row: red finish-error text + full 4-part error line in .detail-reason-raw
 openDetailIdx(4);
 const errDetailHtml=get('rowDetailBody').innerHTML;
 assert.ok(errDetailHtml.includes('<span class="finish-error">HTTP 400</span><div class="detail-reason-raw">HTTP 400 | 请求参数格式错误（项目 proj-public-01） | 请检查后重试 | INVALID_ARGUMENT: bad field</div>'));
 for(const fn of get('copyRowDetailBtn').events.click||[])await fn();
 assert.ok(copied[1].includes('结束原因：HTTP 400 (HTTP 400 | 请求参数格式错误（项目 proj-public-01） | 请检查后重试 | INVALID_ARGUMENT: bad field)'));

 // 4. Active row with raw_status:'请求非法 (｀д´)' only (no local_intercept flag) is still recognized by isInterceptedRow
 const hWithErr=harness();await settle();await settle();
 hWithErr.setData({
  history_columns:[{id:'result',label:'结果',kind:'text'},{id:'raw_status',label:'处理状态',kind:'text'},{id:'error_reason',label:'详细错误',kind:'text'}],
  history:[{raw_status:'请求非法 (｀д´)',result:'请求非法',error_reason:'单项目并发超限 AIzaSyHideThisSecretKey999'}]
 });
 await hWithErr.tick(5);
 const withErrHtml=hWithErr.get('history').innerHTML;
 assert.ok(withErrHtml.includes('class="detail-row is-intercepted"'));
 assert.ok(withErrHtml.includes('<span class="pvp-state pvp-intercept">请求非法</span>'));
 assert.ok(withErrHtml.includes('<span class="pvp-state pvp-intercept">请求非法 (｀д´)</span>'));
 assert.ok(!withErrHtml.includes('intercept-summary'),'result and raw_status columns must never append intercept-summary');
 assert.ok(withErrHtml.includes('单项目并发超限 [已隐藏凭据]'));
 assert.ok(!withErrHtml.includes('AIzaSyHideThisSecretKey999'));
});

test('public status renders 72h chart, tables, header updated clock, period hints and personal range dynamically in server-configured timezone',async()=>{
 const storeMap=new Map([['gpp_status_personal',JSON.stringify(['proj-tz'])]]);
 const els=new Map(),timers=new Map();
 let next=0,clock=Date.UTC(2026,6,15,16,30,45); // 2026-07-15 16:30:45 UTC
 let currentTz='America/New_York',currentTzLabel='UTC-4';
 const curHour=Date.UTC(2026,6,15,16,0,0)/1000; // 12:00 EDT (UTC-4), 01:00 JST next day (UTC+9)
 const startHour=curHour-71*3600;
 const buckets=Array.from({length:72},(_,i)=>({hour:startHour+i*3600,requests:i===71?4:0,success:i===71?4:0,canceled:0}));
 const get=id=>{
  if(!els.has(id)){
   els.set(id,{
    id,value:id==='personalHistoryLimit'?'10':'',textContent:'',className:'',hidden:false,disabled:false,writes:0,attrs:{},events:{},
    addEventListener(n,f){(this.events[n]=this.events[n]||[]).push(f);},
    setAttribute(k,v){this.attrs[k]=v;},
    set innerHTML(v){this.html=v;this.writes++;},
    get innerHTML(){return this.html||'';}
   });
  }
  return els.get(id);
 };
 const ctx=vm.createContext({
  document:{hasFocus:()=>true,hidden:false,getElementById:get,querySelectorAll:()=>[],addEventListener(){}},
  window:{localStorage:{getItem:k=>storeMap.get(k)??null,setItem:(k,v)=>storeMap.set(k,String(v)),removeItem:k=>storeMap.delete(k)},addEventListener(){}},
  Date:Object.assign(function(...a){return new Date(...(a.length?a:[clock]));},{now:()=>clock}),
  AbortController,
  setTimeout:(fn,d)=>{timers.set(++next,{fn,at:clock+d});return next;},
  clearTimeout:id=>timers.delete(id),
  fetch:async url=>{
   if(url==='/status/personal'){
    return {
     ok:true,status:200,
     json:async()=>({
      found:true,range:'today',timezone:currentTz,timezone_label:currentTzLabel,
      since_ms:Date.UTC(2026,6,15,12,0,0),updated_at:clock,merged_count:1,
      identities:[{label:'proj-tz',matched_by:'project_id'}],
      display_names:['proj-tz'],
      summary:{requests:1,success:1,errors:0,canceled:0},
      today_ranks:{},active:[],active_columns:[],
      history:[{started_at:curHour}],history_columns:[{id:'started_at',label:'发起时间',kind:'time'}],
      history_total:1,history_page:1,history_limit:10
     })
    };
   }
   return {
    ok:true,status:200,
    json:async()=>({
     refresh:{pause_when_unfocused:true},
     timezone:currentTz,timezone_label:currentTzLabel,
     updated_at:clock,history_available:true,
     run:{since:Date.UTC(2026,6,15,12,0,0),requests:4,success:4,errors:0,canceled:0},
     policy:{enabled:true,retry_interval_seconds:3,switch_after_429:4},
     hourly_success_72h:{timezone:currentTz,timezone_label:currentTzLabel,hours:72,buckets},
     active:[],active_columns:[],
     history:[{started_at:curHour}],
     history_columns:[{id:'started_at',label:'发起时间',kind:'time'}]
    })
   };
  }
 });
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/public-status.js'),'utf8'),ctx);
 await settle();await settle();

 // 1. America/New_York (UTC-4): 16:30:45Z -> 12:30:45, 16:00Z -> 12:00, 12:00Z -> 08:00
 assert.equal(get('updated').textContent,'更新于 12:30:45');
 assert.equal(get('leaderboardTzLabel').textContent,'UTC-4');
 assert.equal(get('runTodayTzLabel').textContent,'UTC-4');
 assert.equal(get('runYesterdayTzLabel').textContent,'UTC-4');
 assert.ok(get('period').textContent.includes('2026-07-15 08:00:00（UTC-4）'));
 assert.ok(get('loadHourly').innerHTML.includes('<strong>近72小时每小时成功率（含取消） · UTC-4</strong>'));
 assert.ok(get('loadHourly').innerHTML.includes('当前 12:00'));
 assert.ok(get('history').innerHTML.includes('<span>2026-07-15</span><span>12:00:00</span>'));
 assert.equal(get('personalUpdated').textContent,'更新于 12:30:45');
 assert.equal(get('personalPeriod').textContent,'本日统计始于 2026-07-15 08:00:00（UTC-4）');
 assert.ok(get('personalHistory').innerHTML.includes('<span>2026-07-15</span><span>12:00:00</span>'));

 // 2. Hot-switch server timezone to Asia/Tokyo (UTC+9): 16:30:45Z -> 01:30:45 (+1 day), 16:00Z -> 01:00 (+1 day)
 currentTz='Asia/Tokyo';
 currentTzLabel='UTC+9';
 for(let i=0;i<5;i++){
  const [id,item]=[...timers].sort((a,b)=>a[1].at-b[1].at)[0];
  timers.delete(id);clock=item.at;item.fn();
  await settle();await settle();
 }
 assert.equal(get('leaderboardTzLabel').textContent,'UTC+9');
 assert.ok(get('loadHourly').innerHTML.includes('<strong>近72小时每小时成功率（含取消） · UTC+9</strong>'));
 assert.ok(get('loadHourly').innerHTML.includes('当前 01:00'));
 assert.ok(get('history').innerHTML.includes('<span>2026-07-16</span><span>01:00:00</span>'));
 assert.ok(get('period').textContent.includes('2026-07-15 21:00:00（UTC+9）'));
});
