import type {EditorState} from '@codemirror/state';
import {ensureSyntaxTree,syntaxTree} from '@codemirror/language';
import {frontMatterRange} from './editing';

const excludedNodes=/^(FencedCode|CodeBlock|InlineCode|InlineMath|MathBlock|MathFence|MermaidFence|HTMLBlock|HTMLTag|CommentBlock|ProcessingInstructionBlock|URL|Autolink|LinkMark|LinkLabel|LinkTitle|Image|WikiLink|WikiFootnoteMark)$/;
const boundaryPattern=/(?<=[\p{Script=Han}])(?=[A-Za-z0-9])|(?<=[A-Za-z0-9])(?=[\p{Script=Han}])/gu;

function mergeRanges(ranges:[number,number][]):[number,number][] {
 if(!ranges.length)return [];
 ranges.sort((a,b)=>a[0]-b[0]||a[1]-b[1]);
 const merged:[number,number][]=[ranges[0]];
 for(let i=1;i<ranges.length;i++){
  const prev=merged[merged.length-1],next=ranges[i];
  if(next[0]<=prev[1])prev[1]=Math.max(prev[1],next[1]);
  else merged.push(next);
 }
 return merged;
}

export function cjkSpacingChanges(state:EditorState,scope?:{from:number;to:number}):{changes:{from:number;to:number;insert:string}[];count:number} {
 const rangeFrom=scope&&scope.to>scope.from?Math.max(0,scope.from):0;
 const rangeTo=scope&&scope.to>scope.from?Math.min(state.doc.length,scope.to):state.doc.length;
 if(rangeTo<=rangeFrom)return {changes:[],count:0};
 const tree=ensureSyntaxTree(state,rangeTo,5000)||syntaxTree(state);
 const blocked:[number,number][]=[];
 const meta=frontMatterRange(state);
 if(meta)blocked.push([meta.from,meta.to]);
 tree.iterate({
  from:rangeFrom,
  to:rangeTo,
  enter(n){
   if(excludedNodes.test(n.name)){
    blocked.push([n.from,n.to]);
    return false;
   }
   return true;
  },
 });
 const skipped=mergeRanges(blocked);
 const allowed:[number,number][]=[];
 let cursor=rangeFrom;
 for(const [from,to] of skipped){
  if(to<=cursor)continue;
  if(from>cursor)allowed.push([cursor,Math.min(from,rangeTo)]);
  cursor=Math.max(cursor,to);
  if(cursor>=rangeTo)break;
 }
 if(cursor<rangeTo)allowed.push([cursor,rangeTo]);

 const changes:{from:number;to:number;insert:string}[]=[];
 for(const [from,to] of allowed){
  const text=state.sliceDoc(from,to);
  boundaryPattern.lastIndex=0;
  for(const match of text.matchAll(boundaryPattern)){
   const at=from+match.index!;
   changes.push({from:at,to:at,insert:' '});
  }
 }
 return {changes,count:changes.length};
}
