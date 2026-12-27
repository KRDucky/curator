// Independent oracle using Node's SQLite, the engine Profilarr uses. Replay
// the schema and published operations in the same order as Profilarr, stop
// on any failed op. This is test-only and uses the pinned fixture checkouts.
import { DatabaseSync } from 'node:sqlite';
import { readdirSync, readFileSync, existsSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
const [schema, database, profilarr] = process.argv.slice(2);
const db = new DatabaseSync(':memory:', { enableForeignKeyConstraints: true, allowExtension: false, limits: { attach: 0 } });
db.exec('PRAGMA temp_store = MEMORY');
try { db.exec("ATTACH ':memory:' AS isolation_probe"); throw new Error('isolation probe unexpectedly succeeded'); }
catch (err) { if (err.message.includes('unexpectedly')) throw err; }
for (const directory of [join(schema, 'ops'), join(database, 'ops'), join(database,'tweaks')]) {
  if (!existsSync(directory)) continue;
  const names = readdirSync(directory, { withFileTypes: true }).filter(x => x.isFile() && x.name.endsWith('.sql')).map(x => x.name);
  names.sort((a,b) => Number(a.split('.')[0]) - Number(b.split('.')[0]));
  for (const name of names) db.exec(readFileSync(join(directory,name),'utf8'));
}
const result = {};
for (const {name} of db.prepare("SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name").all()) {
  const rows = db.prepare(`SELECT * FROM "${name.replaceAll('"','""')}"`).all();
  for (const row of rows) { delete row.created_at; delete row.updated_at; }
  result[name] = rows;
}
const transformed = {}, transformedProfiles = {};
if (profilarr) {
  const {transformQualityProfile} = await import(pathToFileURL(join(profilarr,"src/lib/server/sync/qualityProfiles/transformer.ts")));
  const {transformCustomFormat} = await import(pathToFileURL(join(profilarr,'src/lib/server/sync/customFormats/transformer.ts')));
  for (const f of result.custom_formats) {
    const conditions = result.custom_format_conditions.filter(c=>c.custom_format_name===f.name).map(c=>{
      const of = table=>result[table].filter(x=>x.custom_format_name===f.name&&x.condition_name===c.name);
      const patterns = of('condition_patterns').map(x=>result.regular_expressions.find(r=>r.name===x.regular_expression_name));
      const size=of('condition_sizes')[0], year=of('condition_years')[0];
      return {name:c.name,type:c.type,arrType:c.arr_type,negate:c.negate===1,required:c.required===1,
        patterns:patterns.map(x=>({name:x.name,pattern:x.pattern})),
        languages:of('condition_languages').map(x=>({name:x.language_name,except:x.except_language===1})),
        sources:of('condition_sources').map(x=>x.source),resolutions:of('condition_resolutions').map(x=>x.resolution),
        qualityModifiers:of('condition_quality_modifiers').map(x=>x.quality_modifier),releaseTypes:of('condition_release_types').map(x=>x.release_type),
        indexerFlags:of('condition_indexer_flags').map(x=>x.flag),size:size&&{minBytes:size.min_bytes,maxBytes:size.max_bytes},years:year&&{minYear:year.min_year,maxYear:year.max_year}};
    });
    for(const app of ['sonarr','radarr']) transformed[`${app}:${f.name}`]=transformCustomFormat({id:f.id,name:f.name,includeInRename:f.include_in_rename===1,conditions},app);
  }
  for (const p of result.quality_profiles) for (const app of ['sonarr','radarr']) {
    const groups=result.quality_groups.filter(g=>g.quality_profile_name===p.name);
    const qualities=result.quality_profile_qualities.filter(q=>q.quality_profile_name===p.name).sort((a,b)=>a.position-b.position).map(q=>({
      type:q.quality_group_name?'group':'quality',referenceId:q.quality_group_name?groups.findIndex(g=>g.name===q.quality_group_name)+1:result.qualities.find(x=>x.name===q.quality_name)?.id,
      name:q.quality_group_name??q.quality_name,position:q.position,enabled:q.enabled===1,upgradeUntil:q.upgrade_until===1,
      members:q.quality_group_name?result.quality_group_members.filter(g=>g.quality_profile_name===p.name&&g.quality_group_name===q.quality_group_name).sort((a,b)=>a.position-b.position||a.quality_name.localeCompare(b.quality_name)).reverse().map(g=>({name:g.quality_name,id:result.qualities.find(x=>x.name===g.quality_name)?.id})):undefined
    }));
    const lang=result.quality_profile_languages.find(l=>l.quality_profile_name===p.name);
    const scores=new Map();for(const r of result.quality_profile_custom_formats.filter(x=>x.quality_profile_name===p.name&&(x.arr_type===app||x.arr_type==='all')).sort((a,b)=>Number(a.arr_type!=='all')-Number(b.arr_type!=='all')))scores.set(r.custom_format_name,{formatName:r.custom_format_name,score:r.score});
    const formatIds=new Map(result.custom_formats.filter(f=>transformed[`${app}:${f.name}`].specifications.length>0).map(f=>[f.name,f.id]));
    const mappings=new Map(result.quality_api_mappings.filter(q=>q.arr_type===app).map(q=>[q.quality_name.toLowerCase(),q.api_name]));
    transformedProfiles[`${app}:${p.name}`]=transformQualityProfile({id:p.id,name:p.name,upgradesAllowed:p.upgrades_allowed===1,minimumCustomFormatScore:p.minimum_custom_format_score,upgradeUntilScore:p.upgrade_until_score,upgradeScoreIncrement:p.upgrade_score_increment,qualities,language:lang?{name:lang.language_name,type:lang.type}:null,customFormats:[...scores.values()]},app,mappings,formatIds);
  }
}
console.log(JSON.stringify({tables:result,formats:transformed,profiles:transformedProfiles}));
db.close();
