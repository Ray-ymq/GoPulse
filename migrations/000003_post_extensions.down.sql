DROP TABLE IF EXISTS post_images;

ALTER TABLE posts
  DROP COLUMN edited_at;
