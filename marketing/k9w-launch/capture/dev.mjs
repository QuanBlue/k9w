import {chromium,page,cmd,sleep} from "./lib.mjs";const b=await chromium.launch();
await Promise.all([(async()=>{const p=await page(b,{w:1120,h:640});await cmd(p,"overview",2200);await p.screenshot({path:"s-pc.png"})})(),(async()=>{const p=await page(b,{w:360,h:760,m:true});await cmd(p,"overview",2200);await p.screenshot({path:"s-ph.png"})})()]);
const q=await page(b);const rect=(sel,re)=>q.evaluate(([sel,re])=>{const e=[...document.querySelectorAll(sel)].filter(e=>new RegExp(re).test(e.textContent)&&!e.children.length);return e.map(e=>{const r=e.getBoundingClientRect();return[e.textContent.slice(0,40),r.x|0,r.y|0,r.width|0,r.height|0]})},[sel,re]);
await cmd(q,"rightsizing shop",1800);await q.keyboard.type("/worker");await q.keyboard.press("Enter");await sleep(800);console.log("rs",JSON.stringify(await rect("*","^(CPU/R|CPU/P|CPU/S|1000m|310m|375m|over)")));
await cmd(q,"deploy shop",1200);await q.keyboard.type("/payments");await q.keyboard.press("Enter");await sleep(400);await q.keyboard.press("Shift+X");await sleep(1200);console.log("xr",JSON.stringify(await rect("*","payments-sync-config|^sync$|kube-root")));
await b.close()
