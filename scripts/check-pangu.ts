import assert from 'node:assert/strict';
import {EditorState} from '@codemirror/state';
import {markdown,markdownLanguage} from '@codemirror/lang-markdown';
import {GFM} from '@lezer/markdown';
import {history,undo} from '@codemirror/commands';
import {MathSyntax} from '../src/math';
import {MermaidSyntax} from '../src/mermaid';
import {WikiSyntax} from '../src/wiki-links';
import {cjkSpacingChanges} from '../src/pangu';

function format(doc:string,scope?:{from:number;to:number}){
 let state=EditorState.create({
  doc,
  extensions:[markdown({base:markdownLanguage,extensions:[GFM,MathSyntax,MermaidSyntax,WikiSyntax]}),history()],
 });
 const {changes,count}=cjkSpacingChanges(state,scope);
 if(count)state=state.update({changes}).state;
 return {text:state.doc.toString(),count,state,original:doc};
}

// Basic CJK-Latin and CJK-digit spacing.
{
 const r=format('中文English混排2026年v1版本');
 assert.equal(r.text,'中文 English 混排 2026 年 v1 版本');
 assert.equal(r.count,6);
 let undone=r.state;
 assert.ok(undo({state:r.state,dispatch:tr=>undone=tr.state}));
 assert.equal(undone.doc.toString(),r.original);
}

// Preserves front matter, code, inline code, math, URLs, images, wiki links, raw HTML.
{
 const src=[
  '---',
  'title: 中文Title',
  'tags: [中文Tag]',
  '---',
  '',
  '正文abc和123。',
  '',
  '保留`代码abc`与$中文x$还有[[双链Title]]。',
  '',
  '访问 https://example.com/中文a 与 ![图片alt](img/中文a.png)。',
  '',
  '```js',
  'const s = "中文abc";',
  '```',
  '',
  '<span data-x="中文a">内部text</span>',
 ].join('\n');
 const want=[
  '---',
  'title: 中文Title',
  'tags: [中文Tag]',
  '---',
  '',
  '正文 abc 和 123。',
  '',
  '保留`代码abc`与$中文x$还有[[双链Title]]。',
  '',
  '访问 https://example.com/中文a 与 ![图片alt](img/中文a.png)。',
  '',
  '```js',
  'const s = "中文abc";',
  '```',
  '',
  '<span data-x="中文a">内部 text</span>',
 ].join('\n');
 const r=format(src);
 assert.equal(r.text,want);
}

// Selection scope formats only the selected range.
{
 const src='第一段abc\n\n第二段def';
 const start=src.indexOf('第二段');
 const r=format(src,{from:start,to:src.length});
 assert.equal(r.text,'第一段abc\n\n第二段 def');
 assert.equal(r.count,1);
}

console.log('PASS: CJK-Latin spacing, exclusions, selection scope, and single-step undo');
