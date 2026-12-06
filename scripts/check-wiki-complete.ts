import assert from 'node:assert/strict';
import {EditorState,StateEffect,StateField,Compartment} from '@codemirror/state';
import {markdown,markdownLanguage} from '@codemirror/lang-markdown';
import {GFM} from '@lezer/markdown';
import {history,undo} from '@codemirror/commands';
import {blockRichMode} from '../src/block-ui';
import {WikiSyntax} from '../src/wiki-links';
import {MathSyntax} from '../src/math';
import {MermaidSyntax} from '../src/mermaid';
import * as wc from '../src/wiki-complete';

const candidates:wc.WikiCandidate[]=[
 {id:'cur',title:'当前文稿',path:'',updated:500},
 {id:'a',title:'项目周报',path:'/tmp/a.md',updated:200},
 {id:'b',title:'项目规划与复盘',path:'/tmp/b.md',updated:400},
 {id:'c',title:'读书笔记',path:'',updated:300},
 {id:'bad',title:'非法[标题]',path:'',updated:999},
];

// Filtering & ranking: current doc sorted last among equals, invalid titles dropped, exact > prefix > substring.
const emptyQ=wc.filterWikiCandidates(candidates,'','cur');
assert.deepEqual(emptyQ.map(c=>c.id),['b','c','a','cur']);
assert.deepEqual(wc.filterWikiCandidates(candidates,'项目','cur').map(c=>c.id),['b','a']);
assert.deepEqual(wc.filterWikiCandidates(candidates,'周报','cur').map(c=>c.id),['a']);

// Syntax / scope trigger tests.
const makeState=(doc:string,pos=doc.length)=>EditorState.create({
 doc,
 selection:{anchor:pos},
 extensions:[markdown({base:markdownLanguage,extensions:[GFM,MathSyntax,MermaidSyntax,WikiSyntax]}),history()],
});

const triggerAt=(doc:string,pos=doc.length)=>wc.findWikiTrigger(makeState(doc,pos),pos);

assert.ok(triggerAt('引用 [[项目'));
assert.equal(triggerAt('转义 \\[[项目'),null,'escaped opening brackets ignored');
assert.equal(triggerAt('三重 [[[项目'),null,'triple brackets ignored');
assert.equal(triggerAt('`[[代码`',4),null,'inline code ignored');
assert.equal(triggerAt('```\n[[代码\n```',8),null,'fenced code ignored');
assert.equal(triggerAt('$[[公式$',4),null,'inline math ignored');
assert.equal(triggerAt('---\ntitle: [[属性\n---\n正文',14),null,'front matter ignored');
assert.equal(triggerAt('[链接](https://a.com/[[x)',22),null,'markdown link destination ignored');
assert.equal(triggerAt('[文 [[x](https://a.com)',7),null,'markdown link label ignored');

// Completion replaces [[query (and trailing ]] if auto-paired) in a single undoable step.
{
 const s=makeState('看 [[项目]] 后面的字',6);
 const next=s.update(wc.applyWikiCompletion(s,2,'项目规划与复盘')).state;
 assert.equal(next.doc.toString(),'看 [[项目规划与复盘]] 后面的字');
 assert.equal(next.selection.main.head,2+'[[项目规划与复盘]]'.length);
 let undone=next;
 assert.ok(undo({state:next,dispatch:tr=>undone=tr.state}));
 assert.equal(undone.doc.toString(),s.doc.toString());
}

// StateField lifecycle: input.type opens, Escape closes, composition/focus/source/readOnly suppress.
const setComposing=StateEffect.define<boolean>(),setFocus=StateEffect.define<boolean>();
const composing=StateField.define({create:()=>false,update:(v,tr)=>tr.effects.reduce((a,e)=>e.is(setComposing)?e.value:a,v)});
const focus=StateField.define({create:()=>false,update:(v,tr)=>tr.effects.reduce((a,e)=>e.is(setFocus)?e.value:a,v)});
const field=wc.createWikiState(composing,focus,()=>({items:candidates,currentID:'cur'}));
const mode=new Compartment();
const create=(rich=true,readOnly=false)=>EditorState.create({
 doc:'',
 extensions:[composing,focus,field,mode.of(rich?blockRichMode.of(true):[]),EditorState.readOnly.of(readOnly),markdown({base:markdownLanguage,extensions:[GFM,WikiSyntax]})],
});
const type=(s:EditorState,text:string)=>s.update({changes:{from:s.selection.main.from,insert:text},selection:{anchor:s.selection.main.head+text.length},userEvent:'input.type'}).state;

let st=type(create(),'[[');
assert.ok(st.field(field));
st=type(st,'项目');
assert.deepEqual(st.field(field)?.items.map(i=>i.id),['b','a']);
st=st.update({effects:wc.wikiSelect.of(1)}).state;
assert.equal(st.field(field)?.index,1);
st=st.update({effects:wc.wikiClose.of(null)}).state;
assert.equal(st.field(field),null);
assert.equal(type(create(false),'[[').field(field),null,'source mode suppresses wiki autocomplete');
assert.equal(type(create(true,true),'[[').field(field),null,'readOnly suppresses wiki autocomplete');
assert.equal(type(create().update({effects:setComposing.of(true)}).state,'[[').field(field),null,'composing suppresses');
assert.equal(type(create().update({effects:setFocus.of(true)}).state,'[[').field(field),null,'focus mode suppresses');

console.log('PASS: wiki autocomplete trigger, scopes, ranking, completion, undo, and guards');
