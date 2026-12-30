const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
function mount(){
 const nodes=new Map(),get=id=>{if(!nodes.has(id))nodes.set(id,{value:id==='subDailyTimeInput'?'12:00':'',checked:false,innerHTML:'',textContent:'',className:'',addEventListener(){}});return nodes.get(id);};
 let sources=[{id:1,name:'<img src=x onerror=bad>',url:'https://example.test/sub?token=sample',enabled:true,last_success:1,last_attempt:1,node_count:3,last_error:'<script>bad</script>'}],settings={auto_refresh:false,daily_time:'04:00',daily_times:['04:00','20:00'],enable_and_test:true,delete_threshold:0,delete_mode:'consecutive'},writes=[],runs=[],polls=0,resets=0,reloads=0;
 const escape=value=>String(value??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
 const api={subscriptions:{list:async()=>({sources,settings,next_fetch:{1:1000}}),save:async row=>{const id=row.id||2;sources=sources.filter(s=>s.id!==id).concat({...row,id});writes.push(row);return {id};},remove:async id=>{sources=sources.filter(s=>s.id!==id)},run:async ids=>{runs.push(ids);return {ok:true}},resetFailures:async()=>{resets++}},settings:{put:async value=>{writes.push(value)}}};
 const ctx=vm.createContext({document:{getElementById:get},API:api,esc:escape,toast(){},showConfirm:(text,fn)=>fn(),loadNodes:async()=>{reloads++},startTestProgressPolling:()=>polls++});
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/page-subscriptions.js'),'utf8'),ctx);
 return {ctx,get,writes,runs,setSettings:s=>settings={...settings,...s},polls:()=>polls,resets:()=>resets,reloads:()=>reloads};
}
test('subscription list escapes secrets-bearing URLs, supports multi-time chips with legacy daily_time fallback, and preserves unsaved policy input on refresh',async()=>{
 const h=mount();await h.ctx.loadSubscriptions();const html=h.get('subscriptionRows').innerHTML;assert.ok(html.includes('&lt;img'));assert.ok(!html.includes('<img'));assert.ok(!html.includes('<script>'));
 assert.deepEqual(Array.from(h.ctx.getSubscriptionDailyTimes()),['04:00','20:00']);
 assert.ok(h.get('subDailyTimesList').innerHTML.includes('04:00')&&h.get('subDailyTimesList').innerHTML.includes('20:00'));
 assert.equal(h.ctx.addSubscriptionDailyTime('12:00'),true);
 assert.deepEqual(Array.from(h.ctx.getSubscriptionDailyTimes()),['04:00','12:00','20:00']);
 h.setSettings({daily_times:undefined,daily_time:'09:45'});
 await h.ctx.loadSubscriptions();
 assert.deepEqual(Array.from(h.ctx.getSubscriptionDailyTimes()),['04:00','12:00','20:00']);
 await h.ctx.loadSubscriptions(true);
 assert.deepEqual(Array.from(h.ctx.getSubscriptionDailyTimes()),['09:45']);
 assert.equal(h.ctx.removeSubscriptionDailyTime('09:45'),false,'must keep at least 1 daily time');
});
test('source editor can save, run, toggle, and delete without touching node records',async()=>{
 const h=mount();await h.ctx.loadSubscriptions();h.get('subEditID').value='0';h.get('subName').value='new source';h.get('subUrl').value='https://example.test/new';h.get('subEnabled').checked=true;
 await h.ctx.saveSubscriptionSource();assert.equal(h.writes[0].url,'https://example.test/new');assert.equal(h.runs.length,0);assert.equal(h.polls(),0);assert.equal(h.get('subUrl').value,'');
 await h.ctx.runSubscriptionsNow([2]);assert.equal(h.runs[0][0],2);assert.equal(h.polls(),1);
 h.ctx.editSubscriptionSource(2);assert.equal(h.get('subEditID').value,2);await h.ctx.toggleSubscriptionSource(2);assert.equal(h.writes.at(-1).enabled,false);await h.ctx.deleteSubscriptionSource(2);assert.ok(!h.get('subscriptionRows').innerHTML.includes('new source'));
});
test('policy validates multi daily_times and delete threshold before saving, reset is explicit',async()=>{
 const h=mount();await h.ctx.loadSubscriptions();
 assert.equal(h.ctx.addSubscriptionDailyTime('24:00'),false);
 assert.equal(h.ctx.addSubscriptionDailyTime('20:00'),false,'duplicate time rejected');
 assert.equal(h.ctx.addSubscriptionDailyTime('15:05'),true);
 assert.equal(h.ctx.removeSubscriptionDailyTime('04:00'),true);
 h.get('probeDeleteThreshold').value='3';h.get('probeDeleteMode').value='total';h.get('subAutoRefresh').checked=true;
 await h.ctx.saveSubscriptionOptions();
 assert.deepEqual(Array.from(h.writes[0].daily_times),['15:05','20:00']);
 assert.equal(h.writes[0].daily_time,'15:05');
 assert.deepEqual(Array.from(h.writes[0].subscription_daily_times),['15:05','20:00']);
 assert.equal(h.writes[0].subscription_daily_time,'15:05');
 assert.equal(h.writes[0].probe_delete_threshold,3);assert.equal(h.writes[0].probe_delete_mode,'total');
 const count=h.writes.length;h.get('probeDeleteThreshold').value='-1';await h.ctx.saveSubscriptionOptions();assert.equal(h.writes.length,count);
 await h.ctx.resetSubscriptionProbeCounts();assert.equal(h.resets(),1);assert.equal(h.reloads(),1);
});
test('pool page exposes all automation controls and still reuses the existing batch progress',()=>{
 const html=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/admin.html'),'utf8');for(const id of ['subscriptionRows','subAutoRefresh','subDailyTimesList','subDailyTimeInput','btnAddSubDailyTime','subEnableAndTest','probeDeleteThreshold','probeDeleteMode','subTimezoneHint'])assert.ok(html.includes('id="'+id+'"'));
 assert.ok(html.includes('每日拉取时间点（按当前系统时区执行，可添加多个）'));
 assert.ok(!html.includes('每日拉取时间点（UTC+8，可添加多个）'));
 assert.ok(html.includes('id="subAutoRefresh" type="checkbox" checked'));
 assert.ok(html.includes('id="subDailyTimeInput" type="time" value="16:30"'));
 assert.ok(html.includes('id="probeDeleteThreshold" type="number" min="0" value="3"'));
 assert.ok(html.includes('默认 3 次'));
 const src=fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/page-subscriptions.js'),'utf8');assert.ok(!src.includes('setInterval'));assert.ok(src.includes('startTestProgressPolling'));assert.ok(html.includes('page-subscriptions.js'));
});

test('subscription policy defaults to auto_refresh enabled, 16:30 daily time fallback, and threshold 3 when settings are omitted',async()=>{
 const nodes=new Map(),get=id=>{if(!nodes.has(id))nodes.set(id,{value:'',checked:false,innerHTML:'',textContent:'',className:'',addEventListener(){}});return nodes.get(id);};
 const ctx=vm.createContext({
  document:{getElementById:get},
  API:{subscriptions:{list:async()=>({sources:[],settings:{},next_fetch:{}})},settings:{put:async()=>{}}},
  esc:String,toast(){},showConfirm:(_,fn)=>fn(),loadNodes:async()=>{},startTestProgressPolling(){}
 });
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/page-subscriptions.js'),'utf8'),ctx);
 await ctx.loadSubscriptions();
 assert.equal(get('subAutoRefresh').checked,true);
 assert.deepEqual(Array.from(ctx.getSubscriptionDailyTimes()),['16:30']);
 assert.equal(get('subDailyTimeInput').value,'16:30');
 assert.equal(get('probeDeleteThreshold').value,3);
});

test('subscriptions page formats timestamps and timezone hint using configured app timezone while preserving [data-app-tz-summary] anchor for hot refresh',async()=>{
 const summarySpan={textContent:'Asia/Shanghai · UTC+8'};
 const nodes=new Map(),get=id=>{
  if(!nodes.has(id)){
   const el={value:'',checked:false,innerHTML:'',textContent:'',className:'',addEventListener(){}};
   if(id==='subTimezoneHint'){
    el.querySelector=sel=>(sel==='[data-app-tz-summary]'?summarySpan:null);
   }
   nodes.set(id,el);
  }
  return nodes.get(id);
 };
 const ts=Math.floor(Date.UTC(2026,6,15,12,0,0)/1000);
 const ctx=vm.createContext({
  document:{
   getElementById:get,
   querySelector:()=>null,
   querySelectorAll:sel=>(sel==='[data-app-tz-summary]'?[summarySpan]:[])
  },
  window:{},
  API:{subscriptions:{list:async()=>({sources:[{id:1,name:'src-1',url:'https://example.test/s',enabled:true,last_success:ts,node_count:1}],settings:{timezone:'America/New_York',timezone_label:'UTC-4'},next_fetch:{1:ts+3600}})},settings:{put:async()=>{}}},
  toast(){},showConfirm:(_,fn)=>fn(),loadNodes:async()=>{},startTestProgressPolling(){}
 });
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/utils.js'),'utf8'),ctx);
 vm.runInContext(fs.readFileSync(path.join(__dirname,'../internal/infra/admin/assets/page-subscriptions.js'),'utf8'),ctx);
 await ctx.loadSubscriptions();
 assert.equal(ctx.getAppTimezone(),'America/New_York');
 assert.ok(get('subscriptionRows').innerHTML.includes('2026-07-15 08:00:00'));
 assert.ok(get('subscriptionRows').innerHTML.includes('2026-07-15 09:00:00'));
 assert.equal(summarySpan.textContent,'America/New_York · UTC-4');
 assert.equal(get('subTimezoneHint').textContent,'','must update [data-app-tz-summary] child without clobbering parent DOM');

 // Subsequent hot timezone switch still refreshes preserved [data-app-tz-summary] anchor
 ctx.setAppTimezone('Asia/Tokyo');
 assert.equal(summarySpan.textContent,'Asia/Tokyo · UTC+9');
});
