-- Three films that Curator can match without asking a provider.
INSERT INTO metadata_cache(provider,resource,key,language,payload,fetched_at,refresh_after,expires_at)
SELECT 'tmdb','movie',id,'en-US',json_build_object('Source','tmdb','SourceID',id,'Kind','movie','Name',name,'Year',year,'IDs',json_build_array(json_build_object('Provider','tmdb','Value',id)))::text::jsonb,now(),now()+interval '1 day',now()+interval '2 days'
FROM (VALUES ('9124','Second Shore',2020),('9125','Paper Lanterns',2018),('9126','The Long Tide',2021)) f(id,name,year);
INSERT INTO quality_profiles(id,app,origin,name,settings,prefer) SELECT uuidv7(),'radarr','user','Films in HD',settings,'trash' FROM (SELECT '{}'::jsonb AS settings) s;
