INSERT INTO root_folders(id,library,path) VALUES(uuidv7(),'tv','/tv');
WITH item AS (INSERT INTO metadata_items(id,kind) VALUES(uuidv7(),'series') RETURNING id)
INSERT INTO titles(id,item_id,kind,library,source_provider,source_id,name,sort_name,path,root_folder_id,tracked,track_new)
 SELECT uuidv7(),item.id,'series','tv','tvdb','321','Northern Lights','northern lights','/tv/Example',root_folders.id,true,false FROM item,root_folders WHERE library='tv';
INSERT INTO metadata_ids(provider,kind,provider_id,item_id,source) SELECT 'tvdb','series','321',id,'manual' FROM metadata_items WHERE kind='series';
INSERT INTO episodes(id,title_id,season,number,source_id,name,tracked) SELECT uuidv7(),id,1,2,'333','The pilot',true FROM titles WHERE kind='series';
INSERT INTO metadata_cache(provider,resource,key,payload,fetched_at,refresh_after,expires_at)
 VALUES ('tvdb','series','321','{"Source":"tvdb","SourceID":"321","Kind":"series","Overview":"Series overview.","Seasons":[{"Number":1,"Overview":"Season overview.","Episodes":[{"Season":1,"Number":2,"SourceID":"333","Overview":"A winter expedition begins."}]}]}',now(),now()+interval '1 day',now()+interval '2 days');
UPDATE metadata_cache SET payload=payload||'{"Cast":[{"Name":"Maria Shore","Role":"Captain"}],"Crew":[{"Name":"Jules Garden","Role":"Director"}],"Rating":7.3,"Artwork":[{"Type":"poster","URL":"https://image.tmdb.org/absent"},{"Type":"poster","URL":"https://image.tmdb.org/alternate"}]}'::jsonb WHERE provider='tmdb';

-- An adopted anime with a total but no episode rows. Only the linked
-- provider supplies a usable list. Keep this after the TV-only inserts.
INSERT INTO root_folders(id,library,path) VALUES(uuidv7(),'anime','/anime');
WITH item AS (INSERT INTO metadata_items(id,kind) VALUES(uuidv7(),'series') RETURNING id)
INSERT INTO titles(id,item_id,kind,library,source_provider,source_id,name,sort_name,year,path,root_folder_id,tracked,track_new)
 SELECT uuidv7(),item.id,'series','anime','anilist','9900123','Moonlit Echo','moonlit echo',2006,'/anime/Moonlit Echo',root_folders.id,true,true FROM item,root_folders WHERE library='anime';
INSERT INTO metadata_ids(provider,kind,provider_id,item_id,source)
 SELECT p,'series',v,item_id,'manual' FROM titles CROSS JOIN (VALUES('anilist','9900123'),('tvdb','9900124')) AS ids(p,v) WHERE library='anime';
INSERT INTO metadata_cache(provider,resource,key,language,payload,fetched_at,refresh_after,expires_at) VALUES
 ('anilist','media','9900123','','{"Source":"anilist","SourceID":"9900123","Kind":"series","Name":"Moonlit Echo","Year":2006,"EpisodeCount":2}',now(),now()+interval '1 day',now()+interval '2 days'),
 ('tvdb','series','9900124','en','{"Source":"tvdb","SourceID":"9900124","Kind":"series","Name":"Moonlit Echo","Year":2006,"EpisodeCount":2}',now(),now()+interval '1 day',now()+interval '2 days'),
 ('tvdb','series_episodes','9900124/default','en','[{"Number":1,"Episodes":[{"Season":1,"Number":1,"SourceID":"9900125","Name":"The lost signal","Aired":"2006-07-09T00:00:00Z"},{"Season":1,"Number":2,"SourceID":"9900126","Name":"The reply","Aired":"2006-07-16T00:00:00Z"}]}]',now(),now()+interval '1 day',now()+interval '2 days');
UPDATE titles SET source_issue='episodes',source_warning='TVDB no longer lists season 2 of this title. The list wasn''t used, so nothing was removed.' WHERE name='Northern Lights';

-- An exact broadcast timestamp, including midnight, is not a date-only episode.
INSERT INTO metadata_cache(provider,resource,key,payload,fetched_at,refresh_after,expires_at)
 VALUES ('anilist','airing_schedule','9900123',jsonb_build_array(jsonb_build_object(
 'mediaId',9900123,'episode',2,'airingAt',extract(epoch FROM date_trunc('day',now(),'UTC')+interval '2 days')::bigint)),
 now(),now()+interval '6 hours',now()+interval '1 day');
