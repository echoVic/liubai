import {messages} from './i18n';
import {icon} from './icons';

export interface QuickSwitchItem {
 kind:'doc'|'folderFile';
 id?:string;
 path:string;
 title:string;
 subtitle:string;
 pinned?:boolean;
 tags?:string[];
 updated?:number;
}

function normPath(path:string):string {
 return path.trim().replace(/[\\/]+/g,'/').toLowerCase();
}

export function filterQuickSwitchItems(items:QuickSwitchItem[],query:string):QuickSwitchItem[] {
 const seenPaths=new Set<string>();
 const deduped:QuickSwitchItem[]=[];
 for(const item of items){
  if(item.kind==='doc'){
   if(item.path)seenPaths.add(normPath(item.path));
   deduped.push(item);
  }
 }
 for(const item of items){
  if(item.kind==='folderFile'&&(!item.path||!seenPaths.has(normPath(item.path)))){
   deduped.push(item);
  }
 }
 const q=query.trim().toLowerCase();
 if(!q){
  return deduped.sort((a,b)=>{
   if(a.kind!==b.kind)return a.kind==='doc'?-1:1;
   if(!!a.pinned!==!!b.pinned)return a.pinned?-1:1;
   return (b.updated||0)-(a.updated||0)||a.title.localeCompare(b.title);
  }).slice(0,60);
 }
 return deduped.map(item=>{
  const title=item.title.toLowerCase();
  const path=(item.path||item.subtitle).toLowerCase();
  const tags=(item.tags||[]).map(t=>t.toLowerCase());
  const score=title===q?0:title.startsWith(q)?1:title.includes(q)?2:tags.some(t=>t.includes(q))?3:path.includes(q)?4:5;
  return {item,score};
 }).filter(entry=>entry.score<5).sort((a,b)=>{
  if(a.score!==b.score)return a.score-b.score;
  if(a.item.kind!==b.item.kind)return a.item.kind==='doc'?-1:1;
  if(!!a.item.pinned!==!!b.item.pinned)return a.item.pinned?-1:1;
  return (b.item.updated||0)-(a.item.updated||0)||a.item.title.localeCompare(b.item.title);
 }).map(entry=>entry.item).slice(0,60);
}

export function createQuickSwitcher(options:{
 dialog:HTMLDialogElement;
 input:HTMLInputElement;
 list:HTMLElement;
 empty:HTMLElement;
 getItems:()=>QuickSwitchItem[];
 currentID:()=>string;
 onSelect:(item:QuickSwitchItem)=>void;
 close:()=>void;
}){
 let currentItems:QuickSwitchItem[]=[];
 const render=()=>{
  currentItems=filterQuickSwitchItems(options.getItems(),options.input.value);
  const current=options.currentID();
  options.list.replaceChildren();
  currentItems.forEach(item=>{
   const button=document.createElement('button');
   button.type='button';
   button.className='quick-switch-item'+(item.id&&item.id===current?' active':'');
   button.tabIndex=-1;
   const main=document.createElement('span');
   main.className='quick-switch-main';
   if(item.pinned){
    const pinIcon=icon('pin');
    pinIcon.classList.add('quick-switch-pin');
    main.append(pinIcon);
   }
   const title=document.createElement('b');
   title.textContent=item.title||messages.fUntitledDocument();
   main.append(title);
   const meta=document.createElement('small');
   meta.textContent=item.subtitle;
   button.append(main,meta);
   button.onclick=()=>{options.close();options.onSelect(item)};
   options.list.append(button);
  });
  options.empty.textContent=messages.fNoMatchingDocuments();
  options.list.append(options.empty);
  options.empty.hidden=currentItems.length>0;
 };
 options.input.addEventListener('input',render);
 options.input.addEventListener('keydown',e=>{
  if(e.isComposing)return;
  const all=Array.from(options.list.querySelectorAll<HTMLButtonElement>('.quick-switch-item'));
  if(e.key==='ArrowDown'){e.preventDefault();all[0]?.focus()}
  else if(e.key==='ArrowUp'){e.preventDefault();all[all.length-1]?.focus()}
  else if(e.key==='Enter'){e.preventDefault();all[0]?.click()}
  else if(e.key==='Escape'){e.preventDefault();options.close()}
 });
 options.list.addEventListener('keydown',e=>{
  const all=Array.from(options.list.querySelectorAll<HTMLButtonElement>('.quick-switch-item'));
  const index=all.indexOf(document.activeElement as HTMLButtonElement);
  if(index<0)return;
  if(e.key==='Escape'){e.preventDefault();options.close();return}
  let next=-1;
  if(e.key==='ArrowDown')next=(index+1)%all.length;
  else if(e.key==='ArrowUp'){next=index-1;if(next<0){e.preventDefault();options.input.focus();return}}
  else if(e.key==='Home')next=0;
  else if(e.key==='End')next=all.length-1;
  if(next>=0){e.preventDefault();all[next]?.focus()}
 });
 return {
  open(){
   options.input.value='';
   render();
  },
  localize(){
   if(options.dialog.open)render();
  },
 };
}
