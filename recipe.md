export PROJECT_ID=fliu-project-alchemy-demo
gcloud projects create $PROJECT_ID
gcloud config set project $PROJECT_ID
gcloud auth login

# You need to enable billing account here

gcloud services enable cloudresourcemanager.googleapis.com secretmanager.googleapis.com servicenetworking.googleapis.com cloudbuild.googleapis.com compute.googleapis.com

export PROJECT_NUMBER=$(gcloud projects describe $PROJECT_ID --format="value(projectNumber)")
export GCE_DEFAULT_SA="${PROJECT_NUMBER}-compute@developer.gserviceaccount.com"

export REGION=asia-southeast1
export REPOSITORY=k8s-operator-repo

gcloud projects add-iam-policy-binding $(gcloud config get-value project) \
    --member="serviceAccount:$GCE_DEFAULT_SA" \
    --role="roles/owner"

# Gitlab deploy token
# Will remove after publish this repo
# Make sure to use the -n flag
echo -n "gldt-xkw-cw3n5_X_eYxBWzfa" | gcloud secrets create gitlab-deploy-token \
    --project=$PROJECT_ID \
    --data-file=-

gcloud artifacts repositories create $REPOSITORY \
    --repository-format=docker \
    --location=$REGION \
    --description="image repo" \
    --project=$PROJECT_ID

gcloud builds submit --config=cloudbuild-provisioning.yaml --region=$REGION --project=$PROJECT_ID
gcloud builds submit --config=cloudbuild-deploy-operator.yaml --worker-pool=projects/$PROJECT_ID/locations/$REGION/workerPools/k8s-worker-pool --region=$REGION --project=$PROJECT_ID