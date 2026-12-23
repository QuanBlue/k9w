// Sample numbers for the film: a Prometheus stand-in. k9w itself, its queries and its views are real.
import http from "node:http";
const dep=(s,ns,n,k="deployment")=>({[s]:n,[`${s}_k8s_namespace_name`]:ns,[`${s}_k8s_${k}_name`]:n});
const e=(a,b,c,f=0,t="")=>({m:{...a,...b,connection_type:t},calls:c,failed:f});const sh=(s,n)=>dep(s,"shop",n),C="client",V="server";
const G=[e(dep(C,"edge","gateway"),sh(V,"web"),182),e(sh(C,"web"),sh(V,"search"),64),e(sh(C,"web"),sh(V,"checkout"),41),e(sh(C,"web"),sh(V,"api"),96),e(sh(C,"checkout"),sh(V,"payments-sync"),12.4,10.8),e(sh(C,"checkout"),sh(V,"mailer"),3.1),e(sh(C,"api"),dep(V,"data","orders-db","statefulset"),88,0,"database"),e(sh(C,"search"),dep(V,"data","cache","statefulset"),140,0,"database"),e(sh(C,"checkout"),dep(V,"data","orders-db","statefulset"),22,0,"database")];
const M=1048576,W=[["shop","worker","worker",.31,118],["shop","search","search",.12,74],["shop","api","api",.009,22],["shop","checkout","checkout",.0082,18],["shop","mailer","mailer",.007,15],["shop","web","web",.0085,17],["billing","invoices","invoices",.041,52]];
const ans=q=>{if(q.includes("traces_service_graph")){const w=[...q.matchAll(/(\w+)\s*=\s*"([^"]*)"/g)].map(x=>[x[1],x[2]]),h=G.filter(g=>w.every(([k,v])=>(g.m[k]??"")===v));
 if(/_bucket/.test(q))return h.map(g=>({metric:g.m,v:/0\.95/.test(q)?.25:.05}));if(/failed_total/.test(q))return h.filter(g=>g.failed).map(g=>({metric:g.m,v:g.failed}));return h.map(g=>({metric:g.m,v:g.calls}))}
 if(/workload/.test(q)){if(!/\{6,10\}/.test(q))return[];return W.map(([n,w,c,cpu,mem])=>({metric:{namespace:n,workload:w,container:c},v:/^count/.test(q)?100000:/cpu_usage/.test(q)?cpu:mem*M*(/^max_over/.test(q)?1.08:1)}))}return[]};
http.createServer((r,s)=>{const u=new URL(r.url,"http://x"),j=d=>{s.writeHead(200,{"content-type":"application/json"});s.end(JSON.stringify({status:"success",data:d}))};let b="";r.on("data",d=>b+=d);r.on("end",()=>{const p=new URLSearchParams(u.search+"&"+b),q=p.get("query")??"",now=Math.floor(Date.now()/1000);
 if(/buildinfo/.test(u.pathname))return j({version:"2.54.1"});
 if(/query_range/.test(u.pathname)){const z=+p.get("end")||now,a=+p.get("start")||z-900,st=Math.max(1,+p.get("step")||15);return j({resultType:"matrix",result:ans(q).map(x=>({metric:x.metric,values:Array.from({length:Math.min(300,Math.floor((z-a)/st)+1)},(_,i)=>[a+i*st,String(x.v*(1+.12*Math.sin(i/3)+.05*Math.cos(i)))])}))})}
 j({resultType:"vector",result:ans(q).map(x=>({metric:x.metric,value:[now,String(x.v)]}))})})}).listen(18290,"127.0.0.1");
