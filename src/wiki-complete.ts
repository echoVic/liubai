import {EditorState,StateEffect,StateField,Prec,type TransactionSpec} from '@codemirror/state';
import {EditorView,ViewPlugin,keymap,type ViewUpdate} from '@codemirror/view';
import {isolateHistory} from '@codemirror/commands';
import {ensureSyntaxTree,syntaxTree} from '@codemirror/language';
import type {SyntaxNode} from '@lezer/common';
import {blockRichMode} from './block-ui';
import {frontMatterRange} from './editing';
import {wikiNodeAllowed} from './wiki-links';
import {messages} from './i18n';

export interface WikiCandidate {id:string;title:string;path:string;updated:number}
interface WikiCompleteState {from:number;start:number;query:string;items:WikiCandidate[];index:number}

const literalBlock=/^(FencedCode|CodeBlock|MathBlock|MathFence|MermaidFence|HTMLBlock)$/;
const invalidTitle=/[\p{Cc}\[\]|]/u;

function inLiteralBlock(state:EditorState,pos:number):boolean {
 const tree=ensureSyntaxTree(state,pos,200)||syntaxTree(state);
 for(const bias of [1,-1] as const){
  for(let node:SyntaxNode|null=tree.resolveInner(pos,bias);node;node=node.parent){
   if(literalBlock.test(node.name))return true;
  }
 }
 return false;
}

export function findWikiTrigger(state:EditorState,pos:number):{from:number;start:number;query:string}|null {
 const meta=frontMatterRange(state);
 if(meta&&pos<=meta.to)return null;
 const line=state.doc.lineAt(pos);
 const before=line.text.slice(0,pos-line.from);
 const openIdx=before.lastIndexOf('[[');
 if(openIdx<0||before[openIdx-1]==='[')return null;
 let slashes=0;
 for(let i=openIdx-1;i>=0&&before[i]==='\\';i--)slashes++;
 if(slashes%2)return null;
 const query=before.slice(openIdx+2);
 if(invalidTitle.test(query)||Array.from(query).length>256)return null;
 const openPos=line.from+openIdx;
 if(inLiteralBlock(state,openPos)||inLiteralBlock(state,pos))return null;
 const tree=ensureSyntaxTree(state,pos,200)||syntaxTree(state);
 if(!wikiNodeAllowed(tree.resolveInner(openPos,1))||!wikiNodeAllowed(tree.resolveInner(pos,-1)))return null;
 return {from:openPos,start:openPos+2,query};
}

export function filterWikiCandidates(candidates:WikiCandidate[],query:string,currentID:string):WikiCandidate[] {
 const q=query.trim().toLowerCase();
 const valid=candidates.filter(c=>{
  const title=c.title.trim();
  return !!title&&!invalidTitle.test(title)&&Array.from(title).length<=256;
 });
 if(!q){
  return valid.sort((a,b)=>{
   const ac=a.id===currentID?1:0,bc=b.id===currentID?1:0;
   if(ac!==bc)return ac-bc;
   if(a.updated!==b.updated)return b.updated-a.updated;
   return a.title.localeCompare(b.title);
  }).slice(0,20);
 }
 return valid.map(item=>{
  const lower=item.title.toLowerCase();
  const score=lower===q?0:lower.startsWith(q)?1:lower.includes(q)?2:3;
  return {item,score};
 }).filter(entry=>entry.score<3).sort((a,b)=>{
  if(a.score!==b.score)return a.score-b.score;
  const ac=a.item.id===currentID?1:0,bc=b.item.id===currentID?1:0;
  if(ac!==bc)return ac-bc;
  if(a.item.updated!==b.item.updated)return b.item.updated-a.item.updated;
  return a.item.title.localeCompare(b.item.title);
 }).map(entry=>entry.item).slice(0,20);
}

export function applyWikiCompletion(state:EditorState,from:number,title:string):TransactionSpec {
 const head=state.selection.main.head;
 const to=state.sliceDoc(head,head+2)===']]'?head+2:head;
 const insert='[['+title.trim()+']]';
 return {
  changes:{from,to,insert},
  selection:{anchor:from+insert.length},
  userEvent:'input.wiki',
  annotations:isolateHistory.of('full'),
  scrollIntoView:true,
 };
}

export const wikiClose=StateEffect.define<null>(),wikiSelect=StateEffect.define<number>();

export function createWikiState(composing:StateField<boolean>,focus:StateField<boolean>,getCandidates:()=>{items:WikiCandidate[];currentID:string}) {
 const enabled=(state:EditorState)=>state.facet(blockRichMode)&&!state.readOnly&&!state.field(composing)&&!state.field(focus);
 const build=(state:EditorState,index=0):WikiCompleteState|null=>{
  const sel=state.selection.main;
  if(!sel.empty)return null;
  const trigger=findWikiTrigger(state,sel.head);
  if(!trigger)return null;
  const {items,currentID}=getCandidates();
  const matches=filterWikiCandidates(items,trigger.query,currentID);
  if(!matches.length)return null;
  return {from:trigger.from,start:trigger.start,query:trigger.query,items:matches,index:Math.min(index,matches.length-1)};
 };
 return StateField.define<WikiCompleteState|null>({
  create:()=>null,
  update(value,tr){
   if(!enabled(tr.state))return null;
   for(const effect of tr.effects){
    if(effect.is(wikiClose))return null;
    if(effect.is(wikiSelect)&&value)return {...value,index:(effect.value+value.items.length)%value.items.length};
   }
   if(!value){
    if(!tr.docChanged||!tr.isUserEvent('input.type'))return null;
    const sel=tr.state.selection.main;
    if(!sel.empty)return null;
    const line=tr.state.doc.lineAt(sel.head);
    if(!line.text.slice(0,sel.head-line.from).includes('[['))return null;
    return build(tr.state,0);
   }
   if(!tr.docChanged)return tr.selection?null:value;
   if(!tr.isUserEvent('input.type')&&!tr.isUserEvent('delete'))return null;
   return build(tr.state,0);
  }
 });
}

const controls=new WeakMap<EditorView,WikiCompleteMenu>();

export function createWikiComplete(composing:StateField<boolean>,focus:StateField<boolean>,getCandidates:()=>{items:WikiCandidate[];currentID:string}) {
 const field=createWikiState(composing,focus,getCandidates);
 const plugin=ViewPlugin.define(view=>new WikiCompleteMenu(view,field,composing));
 const command=(key:string)=>(view:EditorView)=>controls.get(view)?.key(key)||false;
 return [field,plugin,Prec.highest(keymap.of(['ArrowUp','ArrowDown','Enter','Tab','Escape'].map(key=>({key,run:command(key)}))))];
}

class WikiCompleteMenu {
 private menu=document.createElement('div');
 private abort=new AbortController();
 constructor(private view:EditorView,private field:StateField<WikiCompleteState|null>,private composing:StateField<boolean>){
  controls.set(view,this);
  this.menu.id='wiki-complete-menu';
  this.menu.className='menu wiki-menu';
  this.menu.hidden=true;
  this.menu.setAttribute('role','listbox');
  document.body.append(this.menu);
  const signal=this.abort.signal;
  this.menu.addEventListener('pointerdown',e=>e.preventDefault(),{signal});
  this.menu.addEventListener('click',e=>{
   const option=(e.target as HTMLElement).closest<HTMLElement>('[data-wiki-title]');
   if(option)this.apply(option.dataset.wikiTitle!);
  },{signal});
  document.addEventListener('pointerdown',e=>{if(!this.menu.hidden&&!this.menu.contains(e.target as Node))this.close()},{signal});
  document.addEventListener('focusin',e=>{if(!this.menu.hidden&&!view.dom.contains(e.target as Node))this.close()},{signal});
  window.addEventListener('blur',()=>this.close(),{signal});
  window.addEventListener('resize',()=>this.position(),{signal});
  view.scrollDOM.closest('.editor-scroll')?.addEventListener('scroll',()=>this.position(),{passive:true,signal});
  this.render();
 }
 private close(){if(this.view.state.field(this.field))this.view.dispatch({effects:wikiClose.of(null)})}
 private active(){return !this.view.composing&&!this.view.state.field(this.composing)&&!this.view.state.readOnly?this.view.state.field(this.field):null}
 private apply(title:string){
  const value=this.active();
  if(!value)return;
  this.view.dispatch(applyWikiCompletion(this.view.state,value.from,title));
  this.view.focus();
 }
 key(key:string){
  const value=this.active();
  if(!value)return false;
  if(key==='Escape')this.close();
  else if(key==='ArrowDown'||key==='ArrowUp')this.view.dispatch({effects:wikiSelect.of(value.index+(key==='ArrowDown'?1:-1))});
  else this.apply(value.items[value.index].title);
  return true;
 }
 update(u:ViewUpdate){
  if(u.startState.field(this.field)!==u.state.field(this.field)||u.transactions.some(tr=>tr.reconfigured))this.render();
  else if(u.geometryChanged)this.position();
 }
 private render(){
  const value=this.active(),content=this.view.contentDOM;
  this.menu.hidden=!value;
  if(!value){
   for(const attr of ['aria-activedescendant','aria-controls','aria-autocomplete'])content.removeAttribute(attr);
   return;
  }
  this.menu.setAttribute('aria-label',messages.fWikiSuggestions());
  this.menu.replaceChildren(...value.items.map((item,i)=>{
   const button=document.createElement('button');
   button.type='button';
   button.tabIndex=-1;
   button.id='wiki-option-'+i;
   button.className='wiki-option';
   button.dataset.wikiTitle=item.title;
   button.setAttribute('role','option');
   button.setAttribute('aria-selected',String(i===value.index));
   const title=document.createElement('b');
   title.textContent=item.title;
   const sub=document.createElement('small');
   sub.textContent=item.path||messages.fSearchDraft();
   button.append(title,sub);
   return button;
  }));
  content.setAttribute('aria-controls',this.menu.id);
  content.setAttribute('aria-autocomplete','list');
  content.setAttribute('aria-expanded','true');
  content.setAttribute('aria-activedescendant','wiki-option-'+value.index);
  this.menu.querySelector<HTMLElement>('[aria-selected=true]')?.scrollIntoView({block:'nearest'});
  this.position();
 }
 private position(){
  if(this.menu.hidden)return;
  this.view.requestMeasure({
   key:this,
   read:()=>({coords:this.view.coordsAtPos(this.view.state.selection.main.head),width:this.menu.offsetWidth,height:this.menu.offsetHeight}),
   write:({coords,width,height})=>{
    if(!coords||this.menu.hidden)return;
    this.menu.style.left=Math.max(8,Math.min(coords.left,innerWidth-width-8))+'px';
    this.menu.style.top=Math.max(8,Math.min(coords.bottom+6,innerHeight-height-8))+'px';
   },
  });
 }
 destroy(){
  controls.delete(this.view);
  this.abort.abort();
  this.menu.remove();
 }
}
