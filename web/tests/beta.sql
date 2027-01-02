INSERT INTO root_folders(id,library,path) VALUES (uuidv7(),'movies',:'root');
WITH item AS (INSERT INTO metadata_items(id,kind) VALUES (uuidv7(),'movie') RETURNING id)
INSERT INTO titles(id,item_id,kind,library,source_provider,source_id,name,sort_name,year,path,root_folder_id,tracked,track_new)
 SELECT uuidv7(),item.id,'movie','movies','tmdb','123','The Glass Harbor','glass harbor',2024,root_folders.path||'/Example2',root_folders.id,true,false FROM item,root_folders;
INSERT INTO metadata_ids(provider,kind,provider_id,item_id,source) SELECT 'tmdb','movie','123',id,'manual' FROM metadata_items;
INSERT INTO metadata_cache(provider,resource,key,payload,fetched_at,refresh_after,expires_at)
 VALUES ('tmdb','movie','123','{"Source":"tmdb","SourceID":"123","Kind":"movie","Overview":"Verified movie overview.","Runtime":103,"Genres":["Mystery","Drama"],"OriginalName":"El puerto","Aliases":[{"Name":"Harbor"}]}',now(),now()+interval '1 day',now()+interval '2 days');
INSERT INTO media_files(id,title_id,path,size,modified_at,parsed,import_method)
SELECT uuidv7(),id,path||'/film.mkv',4256000000,now(),'{"quality":"webdl-1080p"}','adopted' FROM titles;
UPDATE anidb_state SET bans=1, paused_until=now()+interval '5 hours', pause_reason='Test pause';
INSERT INTO anidb_queue(aid,priority,queued_at) VALUES (11,2,now()),(12,2,now());
