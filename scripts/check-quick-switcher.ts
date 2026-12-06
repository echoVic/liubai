import assert from 'node:assert/strict';
import {filterQuickSwitchItems,type QuickSwitchItem} from '../src/quick-switcher';

const items:QuickSwitchItem[]=[
 {kind:'doc',id:'1',path:'/docs/weekly.md',title:'周报',subtitle:'/docs/weekly.md',pinned:false,updated:100,tags:['工作']},
 {kind:'doc',id:'2',path:'/docs/pin.md',title:'置顶清单',subtitle:'/docs/pin.md',pinned:true,updated:50,tags:['待办']},
 {kind:'doc',id:'3',path:'',title:'随笔草稿',subtitle:'草稿',pinned:false,updated:200},
 {kind:'folderFile',path:'/docs/weekly.md',title:'weekly.md',subtitle:'docs · weekly.md'},
 {kind:'folderFile',path:'/docs/extra/guide.md',title:'guide.md',subtitle:'docs · guide.md'},
];

// Empty query: pinned first, then recent docs by updated desc, then deduplicated folder files.
const all=filterQuickSwitchItems(items,'');
assert.deepEqual(all.map(i=>i.title),['置顶清单','随笔草稿','周报','guide.md']);

// Deduplicated folder file does not appear twice.
assert.equal(all.filter(i=>i.path==='/docs/weekly.md').length,1);

// Query matches title, tag, and folder file path.
assert.deepEqual(filterQuickSwitchItems(items,'guide').map(i=>i.title),['guide.md']);
assert.deepEqual(filterQuickSwitchItems(items,'待办').map(i=>i.title),['置顶清单']);
assert.deepEqual(filterQuickSwitchItems(items,'weekly').map(i=>i.id),['1']);

console.log('PASS: quick switcher ranking, pinning, and folder deduplication');
