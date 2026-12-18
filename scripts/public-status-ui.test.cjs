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
 assert.equal((html.match(/pvp-gray/g)||[]).length,4);
 assert.equal((html.match(/pvp-yellow/g)||[]).length,2);
 assert.equal((html.match(/pvp-blue/g)||[]).length,4);
 assert.equal((html.match(/pvp-green/g)||[]).length,4);
 assert.equal((html.match(/pvp-red/g)||[]).length,6);
 assert.ok(html.includes('class="pvp-state pvp-gray">准备请求 (･ω･)ﾉ</span>'));
 assert.ok(html.includes('class="pvp-state pvp-blue">酝酿中 (･ω･?)</span>'));
 assert.ok(html.includes('class="pvp-state pvp-blue">输出中 (ﾉ&gt;ω&lt;)ﾉ</span>'));
 assert.ok(html.includes('class="pvp-state pvp-green">出字取消 Σ(ﾟДﾟ)!!</span>'));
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
  assert.equal((html.match(/finish-success/g)||[]).length,2);
  assert.equal((html.match(/finish-warning/g)||[]).length,3);
  assert.equal((html.match(/finish-muted/g)||[]).length,1);
  assert.equal((html.match(/finish-error/g)||[]).length,7);
  assert.ok(html.includes('class="finish-success" title="&lt;detail&gt;">出字取消</span>'));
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
 for(const label of ['请求次数','成功','失败（含取消）','成功率','累计输入token','累计输出token','累计缓存token','累计花费','平均首包耗时','平均TTFT','平均总耗时','平均TPS']){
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
 assert.equal(get('personalPeriod').textContent,'上一完整统计日（前一日早 8 点至今日早 8 点）');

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
 // Updated title with UTC+8 and removed verbose copy/counts
 assert.ok(out.includes('<strong>近72小时每小时成功率 · UTC+8</strong>'));
 for(const removed of ['每格 1 小时','总成功率','含取消','成功 13','/ 共 ','(5/5)','title=']){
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
 const headPos=out.indexOf('load-hourly-head'),titlePos=out.indexOf('<strong>近72小时每小时成功率 · UTC+8</strong>'),curPos=out.indexOf('class="load-hourly-current"'),chartPos=out.indexOf('load-hourly-chart'),axisPos=out.indexOf('load-hourly-axis'),footPos=out.indexOf('load-hourly-foot');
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
