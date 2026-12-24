import { createRequire } from "node:module"; import { mkdirSync, rmSync, writeFileSync } from "node:fs"; import { execFileSync } from "node:child_process";
export const {chromium}=createRequire("/")("playwright");
export const sleep=ms=>new Promise(r=>setTimeout(r,ms));
export async function page(b,{w=1040,h=586,d=2,m=false,url="http://127.0.0.1:18200/"}={}){const c=await b.newContext({viewport:{width:w,height:h},deviceScaleFactor:d,isMobile:m,hasTouch:m,colorScheme:"dark",locale:"en-GB"});const p=await c.newPage();p.on("pageerror",e=>console.log("ERR",e.message));await p.goto(url);await p.waitForTimeout(1500);
 for(const e of await p.getByText("×",{exact:true}).all())await e.click({timeout:300}).catch(()=>{});return p}
export const cmd=async(p,t,wait=1300)=>{await p.keyboard.type(":"+t,{delay:15});await p.keyboard.press("Enter");await p.waitForTimeout(wait)};
// records the page while fn runs: every frame is a real screenshot, kept with its time
export async function rec(p,name,fn,{tail=600,s=2}={}){const dir=`frames/${name}`;rmSync(dir,{recursive:true,force:true});mkdirSync(dir,{recursive:true});let on=true,n=0;const T=[],marks={},t0=Date.now();
 const vp=p.viewportSize();const cdp=await p.context().newCDPSession(p);const loop=(async()=>{while(on){const t=Date.now()-t0;const r=await cdp.send('Page.captureScreenshot',{format:'jpeg',quality:92,optimizeForSpeed:true,clip:{x:0,y:0,width:vp.width,height:vp.height,scale:s}});writeFileSync(`${dir}/${String(n).padStart(4,'0')}.jpg`,Buffer.from(r.data,'base64'));T.push(t);n++}})();
 await fn(l=>marks[l]=(Date.now()-t0)/1000);await sleep(tail);on=false;await loop;const end=Date.now()-t0;
 writeFileSync(`${dir}/list.txt`,T.map((t,i)=>`file '${String(i).padStart(4,"0")}.jpg'\nduration ${(((T[i+1]??end)-t)/1000).toFixed(3)}`).join("\n")+`\nfile '${String(n-1).padStart(4,"0")}.jpg'\n`);
 mkdirSync("clips",{recursive:true});execFileSync("ffmpeg",["-v","error","-y","-f","concat","-i",`${dir}/list.txt`,"-vf","fps=30,scale=trunc(iw/2)*2:trunc(ih/2)*2,format=yuv420p","-c:v","libx264","-crf","16","-preset","veryfast","-g","15",`clips/${name}.mp4`]);
 writeFileSync(`clips/${name}.json`,JSON.stringify({end:end/1000,frames:n,marks}));console.log(name,n,"frames",(end/1000).toFixed(1)+"s",JSON.stringify(marks))}
