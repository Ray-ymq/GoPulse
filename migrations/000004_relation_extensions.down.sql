-- 回滚关系扩展：删除好友申请、好友分组、屏蔽与拉黑表。
DROP TABLE IF EXISTS friend_requests;
DROP TABLE IF EXISTS friend_group_members;
DROP TABLE IF EXISTS friend_groups;
DROP TABLE IF EXISTS user_mutes;
DROP TABLE IF EXISTS user_blocks;
