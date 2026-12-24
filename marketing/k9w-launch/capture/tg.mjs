// A stand-in for api.telegram.org: keeps every message the bot sends or edits, with its time.
import http from "node:http";import {writeFileSync} from "node:fs";
let id=100,up=1;const q=[],log=[],msgs={};let wake=null;const chat={id:-1001234567890,type:"supergroup",title:"on-call"},bot={id:7001,is_bot:true,first_name:"k9w",username:"k9w_oncall_bot",can_join_groups:true,can_read_all_group_messages:true},me={id:501,is_bot:false,first_name:"Alice",username:"alice"};
const save=()=>writeFileSync("tg-log.json",JSON.stringify(log,null,1));const push=u=>{q.push({update_id:up++,...u});wake?.()};
http.createServer((r,s)=>{let b="";r.on("data",d=>b+=d);r.on("end",async()=>{const m=r.url.split("/").pop().split("?")[0];let p={};try{p=JSON.parse(b||"{}")}catch{}const ok=x=>{s.writeHead(200,{"content-type":"application/json"});s.end(JSON.stringify({ok:true,result:x}))};
 if(m=="_tap"){push({callback_query:{id:String(Date.now()),from:me,message:{message_id:p.message_id,chat,from:bot,date:Date.now()/1000|0,text:"alert"},chat_instance:"1",data:p.data}});return ok(1)}
 if(m=="_say"){const k=id++;push({message:{message_id:k,from:me,chat,date:Date.now()/1000|0,text:p.text,entities:[{type:"bot_command",offset:0,length:4}]}});log.push({t:Date.now(),op:"user",id:k,p});save();return ok(1)}
 if(m=="sendChatAction"){log.push({t:Date.now(),op:"typing",id:0,p:{...p,text:""}});save()}
 if(m=="getMe")return ok(bot);if(m=="getChat")return ok(chat);if(m=="getChatMember")return ok({status:p.user_id==7001?"administrator":"member",user:p.user_id==7001?bot:me,can_delete_messages:true});if(m=="getChatAdministrators")return ok([{status:"administrator",user:bot,can_delete_messages:true}]);
 if(m=="getUpdates"){if(p.offset)while(q.length&&q[0].update_id<p.offset)q.shift();if(!q.length)await new Promise(f=>{wake=f;setTimeout(f,Math.min(20,(p.timeout||1))*1000)});return ok([...q])}
 if(m=="sendMessage"){const k=id++;msgs[k]=p;log.push({t:Date.now(),op:"send",id:k,p});save();return ok({message_id:k,chat:{...chat,id:p.chat_id},from:bot,date:Date.now()/1000|0,text:p.text})}
 if(m=="editMessageText"){log.push({t:Date.now(),op:"edit",id:p.message_id,p});save();return ok(true)}
 ok(true)})}).listen(18260,"127.0.0.1");
