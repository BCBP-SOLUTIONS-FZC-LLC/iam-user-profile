#!/bin/bash
# Create the S3 bucket used by the signature object store.
awslocal s3 mb s3://user-profile-signatures
echo "Bucket user-profile-signatures created"
