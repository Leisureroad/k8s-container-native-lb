# Create a new project and set up environment 
```
export PROJECT_ID=fliu-project-alchemy-demo
gcloud projects create $PROJECT_ID
gcloud config set project $PROJECT_ID
gcloud auth login
```

# You need to enable billing account here

# Enable services
```
gcloud services enable cloudresourcemanager.googleapis.com secretmanager.googleapis.com servicenetworking.googleapis.com cloudbuild.googleapis.com compute.googleapis.com
```

# Set up other environment variables
```
export PROJECT_NUMBER=$(gcloud projects describe $PROJECT_ID --format="value(projectNumber)")
export GCE_DEFAULT_SA="${PROJECT_NUMBER}-compute@developer.gserviceaccount.com"

export REGION=asia-southeast1
export REPOSITORY=k8s-operator-repo

gcloud projects add-iam-policy-binding $(gcloud config get-value project) \
    --member="serviceAccount:$GCE_DEFAULT_SA" \
    --role="roles/owner"
```

# Gitlab deploy token
Genereate your own deploy token
Go to GitLabs Settings -> Repository -> Deploy tokens -> Add token, replace username and token in following command.
```
echo -n $deploy_token | gcloud secrets create gitlab-deploy-token \
    --project=$PROJECT_ID \
    --data-file=-
```

# Create Image Repo in Artifacts Registry
```
gcloud artifacts repositories create $REPOSITORY \
    --repository-format=docker \
    --location=$REGION \
    --description="image repo" \
    --project=$PROJECT_ID
```

# Cluster provisioning and build
```
gcloud builds submit --config=cloudbuild-provisioning.yaml --region=$REGION --project=$PROJECT_ID
```

# Deploy operator
```
gcloud builds submit --config=cloudbuild-deploy-operator.yaml --worker-pool=projects/$PROJECT_ID/locations/$REGION/workerPools/k8s-worker-pool --region=$REGION --project=$PROJECT_ID
```