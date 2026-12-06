import {messages,activeLocale} from './i18n';
import { EditorState, Compartment, RangeSetBuilder, StateEffect, StateField, type Extension, type Transaction, type ChangeSet } from '@codemirror/state';
import { EditorView, Decoration, WidgetType, ViewPlugin, type DecorationSet, type ViewUpdate, keymap, placeholder } from '@codemirror/view';
import { history,historyKeymap,defaultKeymap,indentWithTab,undo,redo } from '@codemirror/commands';
import { markdown,markdownLanguage,markdownKeymap } from '@codemirror/lang-markdown';
import { languages } from '@codemirror/language-data';
import { syntaxTree,syntaxHighlighting,HighlightStyle,bracketMatching,indentOnInput } from '@codemirror/language';
import { tags } from '@lezer/highlight';
import { searchKeymap,highlightSelectionMatches } from '@codemirror/search';
import {documentSearch} from './document-find';
import { GFM } from '@lezer/markdown';
import type { SyntaxNode } from '@lezer/common';
import {TableWidget,tableComposition,tableLink} from './table-ui';
import {ImageWidget,imageSelection,imageSelected} from './image-ui';
import {imageRanges,tableRanges,mathRanges,mermaidRanges,mapImageRanges} from './images';
import type { Doc } from './types';
import {createBlockUI,blockRichMode,type BlockUIOptions} from './block-ui';
import {createSlashMenu} from './slash';
import {Highlight,inlineTagPairs,tagHosts} from './marks';
import {MathSyntax} from './math';
import {MathWidget} from './math-ui';
import {MermaidWidget} from './mermaid-ui';
import {MermaidSyntax} from './mermaid';
import {extraRanges,extraMarkers,createDetailsFolding,mapExtraRanges} from './extras';
import {CalloutWidget,DetailsWidget,FootnoteWidget,detailsExpanded,footnoteInteractions} from './extras-ui';
import {indentList,safeLink,localDocumentLink,frontMatterRange,linkTarget} from './editing';
import {WikiSyntax,wikiAt,wikiURL,wikiTarget,wikiNodeAllowed} from './wiki-links';
import {createWikiComplete,type WikiCandidate} from './wiki-complete';
import {htmlToMarkdown,pasteText,prefersHTML,replacePasteImage,type PasteImage} from './paste';
import {keyLabel} from './platform';
// Links open on a click with ⌘ on macOS, Ctrl elsewhere.
const linkModifier=keyLabel('Mod');
// ⌘↖/⌘↑ must rest at the absolute document origin. CodeMirror's implicit scroll effect aligns the first line against the 12px format-bar scroll margin, scrolling the 42px top page padding out of view and stopping ~29px short of scrollTop 0. The .cm-scroller is overflow:visible here, so the real scroller is an ancestor.
function resetScrollToTop(view:EditorView){
 let node:HTMLElement|null=view.scrollDOM;
 while(node){
  if(node.scrollHeight>node.clientHeight+1&&/(auto|scroll)/.test(getComputedStyle(node).overflowY))node.scrollTop=0;
  node=node.parentElement
 }
}
function docStart(view:EditorView,extend:boolean){
 view.dispatch({selection:extend?{anchor:view.state.selection.main.anchor,head:0}:{anchor:0},userEvent:'select'});
 resetScrollToTop(view);
 return true
}

export const mode=new Compartment();
export const editorLocale=new Compartment();
export function localizedEditor(){return [placeholder(messages.fStartWithASentence()),EditorView.contentAttributes.of({'aria-label':messages.fDocumentText(),'spellcheck':'false'}),EditorState.phrases.of({
 // The search panel's own phrases are not here: document-find.ts draws its own panel.
 'Go to line':messages.fGoToLine(),'go':messages.fGo(),'close':messages.fClose(),'current match':messages.fCurrentMatch(),'on line':messages.fOnLine(),'replaced match on line $':messages.fReplacedOnLine('$'),'replaced $ matches':messages.fReplacements('$'),
 'folded code':messages.fFoldedContent(),'unfold':messages.fExpandDetails(),
})]}
export const setComposing=StateEffect.define<boolean>();
export const composing=StateField.define<boolean>({create:()=>false,update:(v,tr)=>tr.effects.reduce((a,e)=>e.is(setComposing)?e.value:a,v)});
export const setFocus=StateEffect.define<boolean>();
const focusField=StateField.define<boolean>({create:()=>false,update:(v,tr)=>tr.effects.reduce((a,e)=>e.is(setFocus)?e.value:a,v)});
function activeLines(state:EditorState):DecorationSet{
 if(!state.field(focusField))return Decoration.none;
 let from=state.selection.main.from,to=state.selection.main.to;
 if(from===to){let n=syntaxTree(state).resolveInner(from,-1);while(n.parent&&n.parent.name!=='Document')n=n.parent;if(n.name!=='Document'){from=n.from;to=n.to}}
 const first=state.doc.lineAt(from).number,last=state.doc.lineAt(to).number,b=new RangeSetBuilder<Decoration>();
 for(let i=first;i<=last;i++){const l=state.doc.line(i);b.add(l.from,l.from,Decoration.line({class:'focus-active'}))}return b.finish();
}
const focusDecorations=StateField.define<DecorationSet>({
 create:activeLines,
 update(value,tr){
  if(tr.state.field(composing))return value.map(tr.changes);
  if(!tr.docChanged&&!tr.selection&&tr.startState.field(focusField)===tr.state.field(focusField)&&!tr.startState.field(composing)&&syntaxTree(tr.startState)===syntaxTree(tr.state))return value;
  return activeLines(tr.state);
 },
 provide:field=>EditorView.decorations.from(field)
});
class TaskWidget extends WidgetType {
 readonly locale=activeLocale;
 // No position: a box that only moved keeps its DOM, and a change reads where it is from the DOM.
 constructor(readonly checked:boolean){super()}
 eq(o:TaskWidget){return o.locale===this.locale&&o.checked===this.checked}
 toDOM(view:EditorView){const input=document.createElement('input');input.type='checkbox';input.checked=this.checked;input.className='task-check';input.setAttribute('aria-label',this.checked?messages.fMarkAsIncomplete():messages.fMarkAsComplete());input.onmousedown=e=>e.preventDefault();input.onchange=()=>{if(view.state.readOnly){input.checked=this.checked;return}const from=view.posAtDOM(input);view.dispatch({changes:{from,to:from+3,insert:input.checked?'[x]':'[ ]'},userEvent:'input.task'});view.focus()};return input}
 ignoreEvent(){return true}
}

const colours=HighlightStyle.define([
 {tag:tags.heading,color:'var(--foreground)',fontWeight:'600'},
 {tag:tags.strong,fontWeight:'700'}, {tag:tags.emphasis,fontStyle:'italic'}, {tag:tags.strikethrough,textDecoration:'line-through'},
 {tag:[tags.keyword,tags.bool,tags.null],color:'var(--syntax-keyword)'},
 {tag:[tags.string,tags.regexp],color:'var(--syntax-string)'},
 {tag:[tags.comment,tags.meta],color:'var(--muted-foreground)'},
 {tag:[tags.link,tags.url],color:'var(--link-text,var(--link))'},
 {tag:[tags.number,tags.atom],color:'var(--syntax-keyword)'}
]);
function selectedLines(state:EditorState){
 const lines=state.selection.ranges.map(sel=>({from:state.doc.lineAt(sel.from).from,to:state.doc.lineAt(sel.to).to}));
 return (from:number,to:number)=>lines.some(line=>from<=line.to&&to>=line.from);
}
export function blockDecorations(state:EditorState,resolve:(dest:string)=>Promise<string>):DecorationSet{
 const decorations:{from:number;to:number;dec:Decoration}[]=[],touched=selectedLines(state),meta=frontMatterRange(state);
 // A block on the document's unterminated last line can never be left by its caret, so an empty cursor parked right after the syntax is not an editing position. Mount it as an inline replacement there: the line's widget buffers keep a text-caret home, so typing still lands in the document. Moving into the syntax or selecting text reveals its source as usual.
 const restingAtEnd=(from:number,to:number)=>{const sel=state.selection.main;return to===state.doc.length&&from<to&&sel.empty&&sel.head===to&&touched(from,to)};
 for(const image of imageRanges(state)){
  const rest=restingAtEnd(image.from,image.to);
  if(meta&&image.from<meta.to||touched(image.from,image.to)&&!imageSelected(state,image.from)&&!rest)continue;
  decorations.push({from:image.from,to:image.to,dec:Decoration.replace({widget:new ImageWidget(image.raw,image.from,resolve,composing,imageSelected(state,image.from),state.readOnly,image.quotes,image.listEms),block:!rest})});
 }
 for(const table of tableRanges(state)){
  if(meta&&table.from<meta.to)continue;
  decorations.push({...table,dec:Decoration.replace({widget:new TableWidget(state.sliceDoc(table.from,table.to),table.from,composing,state.readOnly),block:true})});
 }
 for(const formula of mathRanges(state)){
  const rest=restingAtEnd(formula.from,formula.to);
  if(meta&&formula.from<meta.to||touched(formula.from,formula.to)&&!rest)continue;
  decorations.push({...formula,dec:Decoration.replace({widget:new MathWidget(formula.source,true,composing),block:!rest})});
 }
 for(const diagram of mermaidRanges(state)){
  const rest=restingAtEnd(diagram.from,diagram.to);
  if(meta&&diagram.from<meta.to||touched(diagram.from,diagram.to)&&!rest)continue;
  decorations.push({...diagram,dec:Decoration.replace({widget:new MermaidWidget(diagram.source,diagram.from,composing),block:!rest})});
 }
 const builder=new RangeSetBuilder<Decoration>();for(const d of decorations.sort((a,b)=>a.from-b.from))builder.add(d.from,d.to,d.dec);return builder.finish();
}
// Ordinary single-line prose edits cannot change image, table, math or Mermaid widgets. Their ranges are mapped instead of found
// again in the tree; the widgets are made anew, but one that only moved keeps its DOM.
function proseEdit(tr:Transaction){
 if(!tr.docChanged||tr.reconfigured||tr.startState.field(composing)||tr.startState.readOnly!==tr.state.readOnly||tr.startState.field(imageSelection,false)!==tr.state.field(imageSelection,false)||syntaxTree(tr.startState).length!==tr.startState.doc.length||syntaxTree(tr.state).length!==tr.state.doc.length)return false;
 // A position at a paragraph's end only belongs to it looking left, and that is where most typing happens.
 const paragraph=(state:EditorState,pos:number)=>{for(const side of [1,-1] as const){let node:SyntaxNode|null=syntaxTree(state).resolveInner(pos,side);while(node&&node.name!=='Paragraph')node=node.parent;if(node)return node}return null};
 let safe=true;const paragraphs:SyntaxNode[]=[];
 tr.changes.iterChanges((from,to,nextFrom,nextTo,inserted)=>{
  if(!safe)return;const before=paragraph(tr.startState,from),after=paragraph(tr.state,nextFrom);
  if(inserted.lines>1||tr.startState.sliceDoc(from,to).includes('\n')||!before||!after||before.to<to||after.to<nextTo||tr.changes.mapPos(before.from,-1)!==after.from||tr.changes.mapPos(before.to,1)!==after.to||before.getChild('Image')||before.getChild('HTMLTag')||after.getChild('Image')||after.getChild('HTMLTag'))safe=false;
  else paragraphs.push(after);
 });
 return safe&&tr.state.selection.ranges.every(sel=>sel.empty&&paragraphs.some(node=>node.from<=sel.head&&sel.head<=node.to));
}
export function createBlockField(resolve:(dest:string)=>Promise<string>):StateField<DecorationSet>{
 return StateField.define<DecorationSet>({
  create:state=>blockDecorations(state,resolve),
  update(value,tr){
   if(tr.state.field(composing))return value.map(tr.changes);
   const prose=proseEdit(tr);if(prose)mapExtraRanges(tr.startState,tr.state,tr.changes);
   if(prose&&mapImageRanges(tr.startState,tr.state,tr.changes))return blockDecorations(tr.state,resolve);
   if(!tr.docChanged&&!tr.selection&&tr.startState.field(imageSelection,false)===tr.state.field(imageSelection,false)&&tr.startState.readOnly===tr.state.readOnly&&!tr.startState.field(composing)&&syntaxTree(tr.startState)===syntaxTree(tr.state))return value;
   return blockDecorations(tr.state,resolve);
  },
  provide:field=>EditorView.decorations.from(field)
 });
}
export function inlineDecorations(state:EditorState,ranges:readonly {from:number;to:number}[]):DecorationSet{
 const decorations:{from:number;to:number;dec:Decoration}[]=[],touched=selectedLines(state),marked=new Set<string>(),meta=frontMatterRange(state),images=imageRanges(state).filter(i=>ranges.some(range=>i.from<=range.to&&i.to>=range.from)&&(!touched(i.from,i.to)||imageSelected(state,i.from)));
 const diagrams=mermaidRanges(state).filter(d=>ranges.some(range=>d.from<=range.to&&d.to>=range.from)&&!touched(d.from,d.to));
 const tables=tableRanges(state);
 const extras=extraRanges(state),numbers=new Map<string,number>();
 for(const ref of extras.references)if(extras.definitions.has(ref.label)&&!numbers.has(ref.label))numbers.set(ref.label,numbers.size+1);
 const active=(from:number,to:number)=>state.selection.ranges.some(sel=>sel.from<=to&&sel.to>=from);
 // Footnote syntax that carries no link meaning must stay literal (the preview/Markdown renders it as
 // source text): an undefined [^label] reference and the [^label]: token of every block definition.
 // Lezer has no dedicated footnote parse for an undefined ref or a second definition stacked without a
 // blank line, so both surface as Link nodes and would otherwise gain .md-link, lose their brackets and
 // read as broken links. Intervals are resolved from the same extraRanges that drives the widgets.
 const literal:[number,number][]=[];
 for(const ref of extras.references)if(!extras.definitions.has(ref.label)&&!tables.some(t=>ref.from>=t.from&&ref.to<=t.to))literal.push([ref.from,ref.to]);
 for(const def of extras.definitions.values())if(!def.inline)literal.push([def.from,def.from+def.label.length+3]);
 const inLiteral=(from:number,to:number)=>literal.some(([a,b])=>from>=a&&to<=b);
 // References without a definition, which keep their brackets.
 const plain=new Set<number>();
 for(const range of ranges){
  const lineClass=(from:number,to:number,cls:string)=>{
   const first=state.doc.lineAt(Math.max(from,range.from)).number,last=state.doc.lineAt(Math.min(to,range.to)).number;
   for(let i=first;i<=last;i++){const line=state.doc.line(i),key=line.from+cls;if(!marked.has(key)){marked.add(key);decorations.push({from:line.from,to:line.from,dec:Decoration.line({class:cls})})}}
  };
  for(const callout of extras.callouts){
   if(callout.from>range.to||callout.to<range.from)continue;
   lineClass(callout.from,callout.to,'md-callout markdown-alert-'+callout.kind);
   const key=callout.markerFrom+':callout';
   if(callout.markerFrom>=range.from&&callout.markerTo<=range.to&&!touched(callout.markerFrom,callout.markerTo)&&!marked.has(key)){marked.add(key);decorations.push({from:callout.markerFrom,to:callout.markerTo,dec:Decoration.replace({widget:new CalloutWidget(callout.kind)})})}
  }
  for(const detail of extras.details)if(detail.summary>=range.from&&detail.summary<=range.to&&!marked.has(detail.summary+':details')){
   marked.add(detail.summary+':details');decorations.push({from:detail.summary,to:detail.summary,dec:Decoration.widget({widget:new DetailsWidget(detailsExpanded(state,detail),composing),side:-1})});
  }
  for(const definition of extras.definitions.values())if(!definition.inline&&definition.from<=range.to&&definition.to>=range.from)lineClass(definition.from,definition.to,'md-footnote-definition');
  for(const ref of extras.references){
   const key=ref.from+':footnote';if(ref.from<range.from||ref.to>range.to||!numbers.has(ref.label)||active(ref.from,ref.to)||tables.some(t=>ref.from>=t.from&&ref.to<=t.to)||marked.has(key))continue;
   marked.add(key);decorations.push({from:ref.from,to:ref.to,dec:Decoration.replace({widget:new FootnoteWidget(ref.label,numbers.get(ref.label)!)})});
  }
  for(const [from,to] of literal){
   if(from>range.to||to<range.from)continue;
   const key=from+':fn-literal';if(marked.has(key))continue;marked.add(key);
   decorations.push({from:Math.max(from,range.from),to:Math.min(to,range.to),dec:Decoration.mark({class:'md-footnote-literal'})});
  }
  if(meta&&range.from<=meta.to)lineClass(meta.from,meta.to,'md-front-matter');
  // Only visible replacements can own syntax nodes. Index their intervals instead of
  // searching every footnote in a long document for each visible node.
  const hidden=decorations.filter(d=>d.dec.spec.widget instanceof FootnoteWidget||d.dec.spec.widget instanceof CalloutWidget).sort((a,b)=>a.from-b.from);
  const hiddenNode=(from:number,to:number)=>{
   let lo=0,hi=hidden.length;while(lo<hi){const mid=(lo+hi)>>>1;if(hidden[mid].from<=from)lo=mid+1;else hi=mid}
   const owner=hidden[lo-1];return owner&&from>=owner.from&&to<=owner.to;
  };
  syntaxTree(state).iterate({from:range.from,to:range.to,enter:n=>{
   if(meta&&n.to<=meta.to&&n.name!=='Document')return false;
   if(n.to<=range.from||n.from>=range.to)return false;
   const name=n.name;
   if(hiddenNode(n.from,n.to))return false;
   if(images.some(image=>n.from>=image.from&&n.to<=image.to))return false;
   if(tagHosts.test(name))for(const pair of inlineTagPairs(n.node,(a,b)=>state.sliceDoc(a,b))){
    const key=pair.from+':tag';if(marked.has(key))continue;marked.add(key);
    if(pair.closeFrom>pair.openTo)decorations.push({from:pair.openTo,to:pair.closeFrom,dec:Decoration.mark({class:pair.tag==='u'?'md-underline':'md-'+pair.tag})});
    if(!active(pair.from,pair.to))for(const [from,to] of [[pair.from,pair.openTo],[pair.closeFrom,pair.to]])decorations.push({from,to,dec:Decoration.replace({})});
   }
   if(name==='MathBlock'||name==='MathFence'||diagrams.some(d=>n.from>=d.from&&n.to<=d.to))return false;
   if(name==='InlineMath'){
    if(!touched(n.from,n.to)&&!marked.has(n.from+':math')){marked.add(n.from+':math');decorations.push({from:n.from,to:n.to,dec:Decoration.replace({widget:new MathWidget(state.sliceDoc(n.from+1,n.to-1),false,composing)})})}
    return false;
   }
   if(name==='Highlight'){
    const marks=n.node.getChildren('HighlightMark');if(marks.length===2)decorations.push({from:marks[0].to,to:marks[1].from,dec:Decoration.mark({class:'md-highlight'})});
    if(!active(n.from,n.to))for(const mark of marks)decorations.push({from:mark.from,to:mark.to,dec:Decoration.replace({})});
   }
   if(name==='Table')return false;
   if(/^ATXHeading[1-6]$/.test(name))lineClass(n.from,n.from,'md-heading md-h'+name.slice(-1));
   if(name==='Blockquote')lineClass(n.from,n.to,'md-quote');
   if(name==='FencedCode'||name==='MermaidFence')lineClass(n.from,n.to,'md-code-line');
   const add=(dec:Decoration)=>{const key=n.from+':'+n.to+':'+name;if(!marked.has(key)){marked.add(key);decorations.push({from:n.from,to:n.to,dec})}};
   if(name==='WikiLink'){
    if(!wikiNodeAllowed(n.node))return false;
    const match=wikiAt(state.sliceDoc(n.from,n.to),0);
    if(match){
     add(Decoration.mark({class:'md-link md-wiki-link',attributes:{'data-href':wikiURL(match.target),title:messages.fCtrlClickToOpenTheLink(linkModifier)}}));
     if(!active(n.from,n.to))for(const mark of n.node.getChildren('WikiMark'))decorations.push({from:mark.from,to:mark.to,dec:Decoration.replace({})});
    }
    return false;
   }
   if((name==='Link'||name==='LinkReference')&&inLiteral(n.from,n.to))return false;
   const link=(href:string)=>add(Decoration.mark({class:'md-link',attributes:{'data-href':href,title:messages.fCtrlClickToOpenTheLink(linkModifier)}}));
   if(name==='Link'){const href=linkTarget(state,n.node);if(href===null)plain.add(n.from);else link(href)}
   // The reading view links autolinks and bare web addresses; a bare e-mail address stays text there.
   if(name==='Autolink'){const url=n.node.getChild('URL'),text=url?state.sliceDoc(url.from,url.to):'';link(/^[a-z][a-z\d+.-]*:/i.test(text)?text:'mailto:'+text)}
   if(name==='URL'&&!/^(?:Link|Image|Autolink|LinkReference)$/.test(n.node.parent?.name||'')){const text=state.sliceDoc(n.from,n.to),href=/^www\./i.test(text)?'http://'+text:/^[a-z][a-z\d+.-]*:/i.test(text)?text:'';if(href)link(href)}
   if(name==='InlineCode')add(Decoration.mark({class:'md-inline-code'}));
   if(!touched(n.from,n.to)){
    if(name==='TaskMarker'){add(Decoration.replace({widget:new TaskWidget(state.sliceDoc(n.from,n.to).toLowerCase()==='[x]')}));return false}
    const parent=n.node.parent;
    if(parent?.name==='Link'&&!plain.has(parent.from)&&['LinkMark','URL','LinkTitle','LinkLabel'].includes(name)||parent?.name==='Autolink'&&name==='LinkMark'||['HeaderMark','EmphasisMark','CodeMark','QuoteMark','StrikethroughMark'].includes(name))add(Decoration.replace({}));
   }
  }});
 }
 const builder=new RangeSetBuilder<Decoration>();decorations.sort((a,b)=>a.from-b.from||a.dec.startSide-b.dec.startSide||a.to-b.to);
 for(const r of decorations)builder.add(r.from,r.to,r.dec);return builder.finish();
}
export function richExtensions(resolve:(dest:string)=>Promise<string>):Extension{
 const inlinePlugin=ViewPlugin.fromClass(class{
  decorations:DecorationSet;
  constructor(view:EditorView){this.decorations=inlineDecorations(view.state,view.visibleRanges)}
  update(update:ViewUpdate){
   if(update.state.field(composing)){this.decorations=this.decorations.map(update.changes);return}
   if(update.docChanged||update.viewportChanged||update.selectionSet||update.startState.field(imageSelection,false)!==update.state.field(imageSelection,false)||update.startState.field(composing)||update.transactions.some(tr=>tr.effects.length)||syntaxTree(update.startState)!==syntaxTree(update.state))this.decorations=inlineDecorations(update.state,update.view.visibleRanges);
  }
 },{decorations:plugin=>plugin.decorations});
 return [blockRichMode.of(true),imageSelection,extraMarkers,createDetailsFolding(composing),footnoteInteractions(composing),createBlockField(resolve),inlinePlugin];
}
export function createEditor(parent:HTMLElement,doc:Doc,resolve:(dest:string)=>Promise<string>,onChange:(content:boolean,changes?:ChangeSet)=>void,onImage:(files:File[],position?:number)=>void,onCompose:(active:boolean)=>void,onLink:(url:string)=>void,onOpenFiles:(files:File[])=>void,onPasteImage:(image:PasteImage)=>Promise<string>,onPasteError:(error:unknown)=>void,blocks?:BlockUIOptions,wikiCandidates?:()=>{items:WikiCandidate[];currentID:string}){
 const state=EditorState.create({doc:doc.content,selection:{anchor:Math.min(doc.position.anchor||0,doc.content.length),head:Math.min(doc.position.head||0,doc.content.length)},extensions:[
  tableComposition.of((view,active,commit)=>{view.dispatch({effects:setComposing.of(active)});commit?.();onCompose(active)}),
  tableLink.of(onLink),
  history(),composing,focusField,focusDecorations,createSlashMenu(composing,focusField,()=>blocks?.action('image')),wikiCandidates?createWikiComplete(composing,focusField,wikiCandidates):[],blocks?createBlockUI(composing,focusField,blocks):[],markdown({base:markdownLanguage,codeLanguages:languages,extensions:[GFM,Highlight,MathSyntax,MermaidSyntax,WikiSyntax]}),syntaxHighlighting(colours),bracketMatching(),indentOnInput(),highlightSelectionMatches(),documentSearch,
  EditorView.editorAttributes.of(view=>({class:view.state.field(focusField)?'cm-focus-on':''})),
  // ⌘U underlines and ⌘I italicizes like the toolbar, so CodeMirror's undo-selection and select-parent bindings are dropped.
  keymap.of([{key:'Mod-Home',run:v=>docStart(v,false),shift:v=>docStart(v,true)},{mac:'Cmd-ArrowUp',run:v=>docStart(v,false),shift:v=>docStart(v,true)},...(blocks?[{key:'Alt-Shift-ArrowUp',run:()=>{blocks.action('up');return true}},{key:'Alt-Shift-ArrowDown',run:()=>{blocks.action('down');return true}},{key:'Mod-/',run:()=>{blocks.action('menu');return true}}]:[]),...([1,-1] as const).map(direction=>({key:direction>0?'Tab':'Shift-Tab',run:(view:EditorView)=>{if(view.composing||view.state.field(composing)||view.state.readOnly)return false;const spec=indentList(view.state,direction);if(!spec)return false;view.dispatch(spec);return true}})),...markdownKeymap,...historyKeymap.filter(binding=>binding.key!=='Mod-u'),...searchKeymap.filter(binding=>binding.key==='Mod-Alt-g'),...defaultKeymap.filter(binding=>binding.key!=='Mod-i'),indentWithTab]),
  mode.of(richExtensions(resolve)),EditorView.lineWrapping,editorLocale.of(localizedEditor()),
  EditorView.updateListener.of(u=>{if(u.docChanged||u.selectionSet)onChange(u.docChanged,u.changes)}),
  EditorView.domEventHandlers({
   compositionstart:(_e,v)=>{v.dispatch({effects:setComposing.of(true)});onCompose(true);return false},
   compositionend:(_e,v)=>{setTimeout(()=>{if(v.dom.isConnected){v.dispatch({effects:setComposing.of(false)});onCompose(false)}},0);return false},
   click:(event,v)=>{if(v.composing||v.state.field(composing))return false;const a=(event.target as HTMLElement).closest<HTMLElement>('[data-href]');if(a&&(event.metaKey||event.ctrlKey)&&(wikiTarget(a.dataset.href||'')||safeLink(a.dataset.href||'')||localDocumentLink(a.dataset.href||''))){event.preventDefault();onLink(a.dataset.href!);return true}return false},
   paste:(event,view)=>{
    if(view.state.readOnly)return false;
    const clipboard=event.clipboardData,files=Array.from(clipboard?.files||[]).filter(f=>f.type.startsWith('image/')),html=clipboard?.getData('text/html');
    if(files.length&&!(html&&prefersHTML(html))){event.preventDefault();onImage(files);return true}
    if(!html)return false;
    try{
     const result=htmlToMarkdown(html,clipboard?.getData('text/plain')||'');
     event.preventDefault();view.dispatch(pasteText(view.state,result.markdown));
     void (async()=>{for(const image of result.images){
      let text:string;try{text=await onPasteImage(image)}catch(error){text=image.alt;onPasteError(error)}
      if(!view.dom.isConnected)break;
      const spec=replacePasteImage(view.state,image.placeholder,text);if(spec)view.dispatch(spec);
     }})();return true;
    }catch(error){onPasteError(error);return false}
   },
   drop:(event,view)=>{
    const files=Array.from(event.dataTransfer?.files||[]),documents=files.filter(f=>/\.(md|markdown|mdown|mkd|txt)$/i.test(f.name));
    if(documents.length){event.preventDefault();onOpenFiles(documents);return true}
    const images=files.filter(f=>f.type.startsWith('image/'));if(images.length){event.preventDefault();onImage(images,view.posAtCoords({x:event.clientX,y:event.clientY})??undefined);return true}return false;
   }})
 ]});return new EditorView({state,parent});
}
export {undo,redo,EditorState,EditorView};
