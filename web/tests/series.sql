INSERT INTO root_folders(id,library,path) VALUES(uuidv7(),'tv','/tv');
WITH item AS (INSERT INTO metadata_items(id,kind) VALUES(uuidv7(),'series') RETURNING id)
INSERT INTO titles(id,item_id,kind,library,source_provider,source_id,name,sort_name,path,root_folder_id,tracked,track_new)
 SELECT uuidv7(),item.id,'series','tv','tvdb','321','Northern Lights','northern lights','/tv/Example',root_folders.id,true,false FROM item,root_folders WHERE library='tv';
INSERT INTO metadata_ids(provider,kind,provider_id,item_id,source) SELECT 'tvdb','series','321',id,'manual' FROM metadata_items WHERE kind='series';
INSERT INTO episodes(id,title_id,season,number,source_id,name,tracked) SELECT uuidv7(),id,1,2,'333','The pilot',true FROM titles WHERE kind='series';
INSERT INTO metadata_cache(provider,resource,key,payload,fetched_at,refresh_after,expires_at)
 VALUES ('tvdb','series','321','{"Source":"tvdb","SourceID":"321","Kind":"series","Overview":"Series overview.","Seasons":[{"Number":1,"Overview":"Season overview.","Episodes":[{"Season":1,"Number":2,"SourceID":"333","Overview":"A winter expedition begins."}]}]}',now(),now()+interval '1 day',now()+interval '2 days');
UPDATE metadata_cache SET payload=payload||'{"Cast":[{"Name":"Maria Shore","Role":"Captain"}],"Crew":[{"Name":"Jules Garden","Role":"Director"}],"Rating":7.3,"Artwork":[{"Type":"poster","URL":"https://image.tmdb.org/absent"},{"Type":"poster","URL":"https://image.tmdb.org/alternate"}]}'::jsonb WHERE provider='tmdb';
