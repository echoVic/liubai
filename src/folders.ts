import {messages} from './i18n';
import {icon} from './icons';
import type {FolderEntry,MountedFolder} from './types';

export function flattenFolderFiles(folders:MountedFolder[]):{folderName:string;entry:FolderEntry}[] {
 const out:{folderName:string;entry:FolderEntry}[]=[];
 const walk=(folderName:string,entries:FolderEntry[])=>{
  for(const entry of entries){
   if(entry.isDir){
    if(entry.children?.length)walk(folderName,entry.children);
   }else{
    out.push({folderName,entry});
   }
  }
 };
 for(const folder of folders){
  if(!folder.missing)walk(folder.name,folder.entries);
 }
 return out;
}

export function createFolderTree(options:{
 section:HTMLElement;
 list:HTMLElement;
 currentDocID:()=>string;
 onOpenFile:(path:string)=>void;
 onNewFile:(dirPath:string)=>void;
 onRemoveFolder:(path:string)=>void;
}){
 const expanded=new Set<string>();
 let knownRoots=new Set<string>();
 let latest:MountedFolder[]=[];

 const renderEntries=(container:HTMLElement,entries:FolderEntry[],depth:number)=>{
  const current=options.currentDocID();
  for(const entry of entries){
   if(entry.isDir){
    const isOpen=expanded.has(entry.path);
    const row=document.createElement('div');
    row.className='folder-row folder-dir';
    row.style.paddingLeft=(depth*12)+'px';
    const toggle=document.createElement('button');
    toggle.type='button';
    toggle.className='folder-entry-btn';
    toggle.setAttribute('aria-expanded',String(isOpen));
    toggle.append(icon(isOpen?'folder-open':'folder'));
    const label=document.createElement('span');
    label.textContent=entry.name;
    toggle.append(label);
    toggle.onclick=()=>{
     if(expanded.has(entry.path))expanded.delete(entry.path);
     else expanded.add(entry.path);
     render(latest);
    };
    const add=document.createElement('button');
    add.type='button';
    add.className='folder-row-action';
    add.setAttribute('aria-label',messages.fNewFileInFolder());
    add.dataset.tip=messages.fNewFileInFolder();
    add.append(icon('plus'));
    add.onclick=()=>options.onNewFile(entry.path);
    row.append(toggle,add);
    container.append(row);
    if(isOpen&&entry.children?.length){
     renderEntries(container,entry.children,depth+1);
    }
    continue;
   }
   const row=document.createElement('div');
   row.className='folder-row folder-file';
   row.style.paddingLeft=(depth*12)+'px';
   const fileBtn=document.createElement('button');
   fileBtn.type='button';
   fileBtn.className='folder-entry-btn'+(entry.docID&&entry.docID===current?' active':'');
   fileBtn.title=entry.path;
   fileBtn.append(icon('file-text'));
   const label=document.createElement('span');
   label.textContent=entry.name;
   fileBtn.append(label);
   fileBtn.onclick=()=>options.onOpenFile(entry.path);
   row.append(fileBtn);
   container.append(row);
  }
 };

 const render=(folders:MountedFolder[])=>{
  latest=folders;
  options.section.hidden=folders.length===0;
  options.list.replaceChildren();
  if(!folders.length){
   knownRoots=new Set();
   return;
  }
  const nextRoots=new Set<string>();
  for(const folder of folders){
   nextRoots.add(folder.path);
   if(!knownRoots.has(folder.path))expanded.add(folder.path);
  }
  knownRoots=nextRoots;
  for(const folder of folders){
   const block=document.createElement('div');
   block.className='folder-group';
   const isOpen=expanded.has(folder.path);
   const head=document.createElement('div');
   head.className='folder-root-row';
   const toggle=document.createElement('button');
   toggle.type='button';
   toggle.className='folder-entry-btn folder-root-btn';
   toggle.setAttribute('aria-expanded',String(isOpen));
   toggle.title=folder.path;
   toggle.append(icon(isOpen?'folder-open':'folder'));
   const name=document.createElement('b');
   name.textContent=folder.name;
   toggle.append(name);
   toggle.onclick=()=>{
    if(expanded.has(folder.path))expanded.delete(folder.path);
    else expanded.add(folder.path);
    render(latest);
   };
   const add=document.createElement('button');
   add.type='button';
   add.className='folder-row-action';
   add.setAttribute('aria-label',messages.fNewFileInFolder());
   add.dataset.tip=messages.fNewFileInFolder();
   add.append(icon('plus'));
   add.onclick=()=>options.onNewFile(folder.path);
   if(folder.missing)add.disabled=true;
   const remove=document.createElement('button');
   remove.type='button';
   remove.className='folder-row-action';
   remove.setAttribute('aria-label',messages.fRemoveFolder());
   remove.dataset.tip=messages.fRemoveFolder();
   remove.textContent='×';
   remove.onclick=()=>options.onRemoveFolder(folder.path);
   head.append(toggle,add,remove);
   block.append(head);
   if(isOpen){
    if(folder.missing){
     const note=document.createElement('p');
     note.className='folder-note';
     note.textContent=messages.fFolderMissing();
     block.append(note);
    }else if(!folder.entries.length){
     const note=document.createElement('p');
     note.className='folder-note';
     note.textContent=messages.fFolderEmpty();
     block.append(note);
    }else{
     const tree=document.createElement('div');
     tree.className='folder-tree';
     renderEntries(tree,folder.entries,1);
     if(folder.truncated){
      const note=document.createElement('p');
      note.className='folder-note';
      note.textContent=messages.fFolderTruncated();
      tree.append(note);
     }
     block.append(tree);
    }
   }
   options.list.append(block);
  }
 };

 return {
  set(folders:MountedFolder[]){render(folders)},
  refreshActive(){if(latest.length)render(latest)},
  get(){return latest},
 };
}
