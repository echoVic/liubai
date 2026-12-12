import {pageLocale,messages,CatalogError} from './i18n';
import type {ThemeID,AutoSwitch} from './theme';
export interface Appearance {theme:ThemeID;auto:AutoSwitch;lightTheme:ThemeID;darkTheme:ThemeID;followSystem?:boolean;fontSize?:number;lineWidth?:'normal'|'wide'|'full';layout?:'single'|'split'|'read';source?:boolean;sidebarDocked?:boolean;outlineHidden?:boolean;typewriterFocus?:boolean}
export interface CaptureSettings {enabled:boolean;shortcut:string;openAtLogin:boolean}
interface Position {anchor:number;head:number;scroll:number}
type StatusCode='draftSaved'|'fileSaved'|'fileUnavailable'|'diskUnreadable'|'diskReloaded'|'reloadRecoveryFailed'|'diskConflict'|'imageSaveFailed'|'fileSaveFailed'|'fileReadOnly'|'saveFailed'|'recoveryUpdateFailed';
export interface Doc {id:string;title:string;customTitle?:boolean;content:string;path:string;updated:number;revision:number;position:Position;conflict:boolean;status:string;statusCode?:StatusCode;pinned?:boolean}
export interface DocStatus {id:string;revision:number;conflict:boolean;status:string;statusCode?:StatusCode}
export interface Summary {id:string;title:string;path:string;updated:number;excerpt:string;tags?:string[];warning?:string;pinned?:boolean}
export interface TagEditResult {document:Doc;changes:{from:number;to:number;insert:string}[];summary:Summary}
export interface FolderEntry {name:string;path:string;isDir:boolean;docID?:string;children?:FolderEntry[]}
export interface MountedFolder {path:string;name:string;missing?:boolean;truncated?:boolean;entries:FolderEntry[]}
export interface UnusedImageInfo {name:string;size:number}
export interface UnusedImagesResult {dir:string;files:UnusedImageInfo[];totalBytes:number}
export interface CleanImagesResult {removed:number;freedBytes:number}
interface SearchRange {from:number;to:number}
export interface SearchHit extends SearchRange {line:number;text:string;before:string;after:string}
export interface SearchItem {id:string;title:string;path:string;updated:number;revision:number;titleMatch:SearchRange|null;hits:SearchHit[];moreHits:boolean}
export interface SearchResponse {items:SearchItem[];total:number;truncated:boolean}
export interface WikiResolveRequest {sourceID:string;revision:number;target:string}
export interface BacklinkResponse {documentID:string;revision:number;status:'ready'|'unnamed'|'ambiguous';items:SearchItem[];total:number;truncated:boolean}
export interface DocumentFilterRequest {query:string;tag:string}
export interface TagSummary {name:string;count:number}
interface DocumentFilterItem {document:SearchItem;tags:string[];excerpt:string}
export interface DocumentFilterResponse {items:DocumentFilterItem[];total:number;truncated:boolean;tags:TagSummary[];recent:Summary[]}
interface CaptureRequest {text:string;tags:string[];targetID:string;revision:number}
export interface CaptureAppendResult {document:Doc;changes:{from:number;to:number;insert:string}[];summary:Summary}
export interface LocaleNotice {key?:string;args?:Record<string,unknown>;text?:string}
export interface WorkspaceState {current:Doc;recent:Summary[];appearance:Appearance;notices?:string[];noticeMessages?:LocaleNotice[];quarantineDir?:string}
export interface ImageResult {destination:string;url:string;name:string;markdown:string}
export interface ExportResult {path:string;missing:string[];external:number;document:Doc;cancelled:boolean;changes?:{from:number;to:number;insert:string}[]}
// A change an agent asks for with the liubai command, and what it did (agent_write.go, agent_undo.go).
interface AgentArgs {id?:string;query?:string;title?:string;tag?:string;tags?:string[];add?:string[];remove?:string[];limit?:number;revision?:number;content?:string}
export interface AgentApplyRequest {agent:string;command:string;args:AgentArgs;currentID?:string;editing?:boolean}
interface AgentReply {id:string;title:string;revision?:number;change?:string;warning?:string}
interface AgentEdit {id:string;changes:{from:number;to:number;insert:string}[];document:Doc}
interface AgentFailure {code:string;message:string}
export interface AgentUndoDoc {id:string;title:string;result:'restored'|'recovery'|'kept'|'missing'|'title-changed'|'file-missing';copy?:string}
export interface AgentResult {reply?:AgentReply;undo?:AgentUndoDoc[];error?:AgentFailure;edits:AgentEdit[];recent:Summary[];deleted:string[];state?:WorkspaceState}
declare global {interface Window {liubaiAppendCapture(request:CaptureRequest):Promise<Summary>;liubaiAgentApply(request:AgentApplyRequest):Promise<AgentResult>;liubaiAgentUndo(id:string):Promise<AgentResult>;mygo?:{locale?:string;call<T>(method:string,...args:unknown[]):Promise<T>;on<T>(name:string,fn:(data:T)=>void):void}}}
export const desktop=!!window.mygo;
export async function call<T>(method:string,...args:unknown[]):Promise<T>{
 if(window.mygo)return window.mygo.call<T>('Desktop.'+method,...args);
 // A stopped server rejects the request; say the same thing as for an error response.
 const response=await fetch('/api',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({method,args,locale:pageLocale()})}).catch(()=>null);
 if(!response?.ok)throw Error(messages.fTheLocalServiceIsUnavailableKeepThisWindowOpen());
 const result=await response.json();if(result.error)throw new CatalogError(result.errorCode||'',result.errorArgs||{},result.error);return result.value as T;
}
